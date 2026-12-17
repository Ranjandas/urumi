package driver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
	"golang.org/x/crypto/ssh"
)

func TestSSHHostKeys(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "host_keys.json")
	target := func(port int) driver.TargetEndpoint {
		return driver.TargetEndpoint{
			ID: "vm", Host: "127.0.0.1", Ports: map[string]int{"ssh": port},
			Transport: schema.TransportSpec{Type: "ssh", User: "u", Port: port},
			Metadata:  map[string]any{"sshPassword": "lab-pass", metaHostKeyFile: file},
		}
	}
	run := func(target driver.TargetEndpoint) error {
		_, err := SSHExec(ctx, target, driver.ExecRequest{Cmd: "echo", Args: []string{"hi"}})
		return err
	}
	first, _, _ := startMockSSHServer(t, t.TempDir())
	rebuilt, _, _ := startMockSSHServer(t, t.TempDir())

	for range 2 {
		if err := run(target(first)); err != nil {
			t.Fatalf("the first key should be accepted: %v", err)
		}
	}
	var changed *driver.HostKeyChangedError
	if err := run(target(rebuilt)); !errors.As(err, &changed) {
		t.Fatalf("a changed key should block the connection, got %v", err)
	}
	if _, err := SSHOpenPTY(ctx, target(rebuilt), driver.PTYOptions{}); !errors.As(err, &changed) {
		t.Fatalf("a changed key should block terminals, got %v", err)
	}
	if err := NewTerraformDriver(t.TempDir()).TrustHostKey(target(rebuilt), changed.Got); err != nil {
		t.Fatal(err)
	}
	if err := run(target(rebuilt)); err != nil {
		t.Fatalf("a trusted key should be accepted: %v", err)
	}
	if err := run(target(first)); !errors.As(err, &changed) {
		t.Fatalf("the old key should not be accepted any more, got %v", err)
	}
}

func TestSSHHostKeyFromPackOutputs(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	port, _, _ := startMockSSHServer(t, t.TempDir())
	target := driver.TargetEndpoint{
		ID: "vm", Host: "127.0.0.1",
		Transport: schema.TransportSpec{Type: "ssh", User: "u", Port: port},
		Metadata: map[string]any{
			"sshPassword": "lab-pass", metaHostKeyFile: filepath.Join(t.TempDir(), "host_keys.json"),
			metaHostKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey())),
		},
	}
	var changed *driver.HostKeyChangedError
	if _, err := SSHExec(context.Background(), target, driver.ExecRequest{Cmd: "echo"}); !errors.As(err, &changed) {
		t.Fatalf("a key other than the one from the outputs should be refused on first use, got %v", err)
	}
}
