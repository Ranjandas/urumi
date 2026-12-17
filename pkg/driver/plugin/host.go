package plugin

import (
	"context"
	"fmt"
	"os/exec"
	"time"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/go-plugin"
)

// ManagedDriver wraps a running go-plugin subprocess and implements pkgdriver.Driver.
type ManagedDriver struct {
	pkgdriver.Driver
	Path   string
	client *plugin.Client
}

// Launch starts an external driver binary over hashicorp/go-plugin gRPC and verifies its handshake.
func Launch(binPath string) (*ManagedDriver, error) {
	return LaunchCmd(exec.Command(binPath), binPath)
}

// LaunchCmd launches a plugin subprocess using a preconstructed exec.Cmd (primarily for testing).
func LaunchCmd(cmd *exec.Cmd, label string) (*ManagedDriver, error) {
	client := plugin.NewClient(&plugin.ClientConfig{
		HandshakeConfig: Handshake,
		Plugins:         map[string]plugin.Plugin{PluginName: &GRPCPlugin{}},
		Cmd:             cmd,
		// Without this, other users of a Windows computer could connect to the plugin.
		AutoMTLS:         true,
		AllowedProtocols: []plugin.Protocol{plugin.ProtocolGRPC},
		Logger:           hclog.NewNullLogger(),
	})

	rpcClient, err := client.Client()
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("connect plugin %s: %w", label, err)
	}

	raw, err := rpcClient.Dispense(PluginName)
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("dispense driver plugin %s: %w", label, err)
	}

	drv, ok := raw.(pkgdriver.Driver)
	if !ok {
		client.Kill()
		return nil, fmt.Errorf("plugin %s returned unexpected type %T", label, raw)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	meta, err := drv.Metadata(ctx)
	if err != nil {
		client.Kill()
		return nil, fmt.Errorf("query plugin metadata %s: %w", label, err)
	}
	if meta.Name == "" {
		client.Kill()
		return nil, fmt.Errorf("plugin %s returned empty driver name", label)
	}

	return &ManagedDriver{
		Driver: drv,
		Path:   label,
		client: client,
	}, nil
}

// Close terminates the external plugin subprocess.
func (m *ManagedDriver) Close() {
	if m != nil && m.client != nil {
		m.client.Kill()
	}
}
