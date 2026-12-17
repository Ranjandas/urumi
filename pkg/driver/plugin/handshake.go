package plugin

import (
	"os"
	"time"

	"context"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/driver/plugin/driverv1"
	"github.com/Ranjandas/urumi/pkg/version"
	"github.com/hashicorp/go-plugin"
	"google.golang.org/grpc"
)

const (
	// ProtocolVersion is the negotiated go-plugin protocol version.
	ProtocolVersion uint = 1

	// PluginName is the registered go-plugin key in the dispense map.
	PluginName = "driver"
)

// Handshake secures plugin startup against mismatched external binaries.
var Handshake = plugin.HandshakeConfig{
	ProtocolVersion:  ProtocolVersion,
	MagicCookieKey:   "URUMI_DRIVER_PLUGIN",
	MagicCookieValue: version.DriverPluginProtocol,
}

// GRPCPlugin adapts pkgdriver.Driver to hashicorp/go-plugin over gRPC.
type GRPCPlugin struct {
	plugin.Plugin
	Impl pkgdriver.Driver
}

func (p *GRPCPlugin) GRPCServer(_ *plugin.GRPCBroker, s *grpc.Server) error {
	driverv1.RegisterDriverServiceServer(s, &grpcServer{impl: p.Impl})
	return nil
}

func (p *GRPCPlugin) GRPCClient(_ context.Context, _ *plugin.GRPCBroker, c *grpc.ClientConn) (any, error) {
	return &GRPCClient{rpc: driverv1.NewDriverServiceClient(c)}, nil
}

// Serve starts an external Urumi driver plugin gRPC server and blocks until shutdown.
func Serve(impl pkgdriver.Driver) {
	go exitAfterParent(os.Getppid())
	plugin.Serve(&plugin.ServeConfig{
		HandshakeConfig: Handshake,
		Plugins: map[string]plugin.Plugin{
			PluginName: &GRPCPlugin{Impl: impl},
		},
		GRPCServer: plugin.DefaultGRPCServer,
	})
}

// exitAfterParent ends the plugin when Urumi is gone without closing it, for example after a crash.
// Calls in progress are cancelled with the connection, and get time to stop what they started.
func exitAfterParent(parent int) {
	for os.Getppid() == parent {
		time.Sleep(time.Second)
	}
	time.Sleep(10 * time.Second)
	os.Exit(1)
}
