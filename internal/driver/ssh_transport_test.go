package driver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/schema"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func startMockSSHServer(t *testing.T, rootDir string) (int, string, *atomic.Bool) {
	t.Helper()

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	var resized atomic.Bool

	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "lab-pass" {
				return nil, nil
			}
			return nil, fmt.Errorf("bad password")
		},
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleMockSSHConn(conn, cfg, rootDir, &resized)
		}
	}()

	return ln.Addr().(*net.TCPAddr).Port, "lab-pass", &resized
}

func handleMockSSHConn(conn net.Conn, cfg *ssh.ServerConfig, rootDir string, resized *atomic.Bool) {
	sConn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		_ = conn.Close()
		return
	}
	defer sConn.Close()
	go ssh.DiscardRequests(reqs)

	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unknown channel")
			continue
		}
		ch, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		go handleMockSSHSession(ch, requests, rootDir, resized)
	}
}

func handleMockSSHSession(ch ssh.Channel, requests <-chan *ssh.Request, rootDir string, resized *atomic.Bool) {
	defer ch.Close()

	for req := range requests {
		switch req.Type {
		case "pty-req":
			_ = req.Reply(true, nil)
		case "window-change":
			resized.Store(true)
			_ = req.Reply(true, nil)
		case "exec":
			if len(req.Payload) < 4 {
				_ = req.Reply(false, nil)
				return
			}
			cmdLen := binary.BigEndian.Uint32(req.Payload[:4])
			cmdStr := string(req.Payload[4 : 4+cmdLen])
			_ = req.Reply(true, nil)

			exitStatus := uint32(0)
			if strings.Contains(cmdStr, "fail-now") {
				_, _ = io.WriteString(ch.Stderr(), "boom\n")
				exitStatus = 7
			} else {
				_, _ = io.WriteString(ch, "exec:"+cmdStr+"\n")
			}
			var statusPayload [4]byte
			binary.BigEndian.PutUint32(statusPayload[:], exitStatus)
			_, _ = ch.SendRequest("exit-status", false, statusPayload[:])
			return
		case "shell":
			_ = req.Reply(true, nil)
			go func() {
				buf := make([]byte, 1024)
				for {
					n, err := ch.Read(buf)
					if n > 0 {
						_, _ = ch.Write([]byte("echo:" + string(buf[:n])))
						if strings.Contains(string(buf[:n]), "quit") {
							var statusPayload [4]byte
							_, _ = ch.SendRequest("exit-status", false, statusPayload[:])
							_ = ch.Close()
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
		case "subsystem":
			if len(req.Payload) >= 4 {
				n := binary.BigEndian.Uint32(req.Payload[:4])
				sub := string(req.Payload[4 : 4+n])
				if sub == "sftp" {
					_ = req.Reply(true, nil)
					srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(rootDir))
					if err == nil {
						_ = srv.Serve()
						_ = srv.Close()
					}
					return
				}
			}
			_ = req.Reply(false, nil)
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func TestSSHAndSFTPTransports(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	port, pass, resized := startMockSSHServer(t, root)

	target := driver.TargetEndpoint{
		ID:   "vm1",
		Host: "127.0.0.1",
		Transport: schema.TransportSpec{
			Type: "ssh",
			Host: "127.0.0.1",
			User: "candidate",
			Port: port,
		},
		Capabilities: schema.TargetCapabilities{
			Terminal: true,
			Editor: &schema.EditorSpec{
				Enabled:  true,
				RootPath: root,
			},
		},
		Metadata: map[string]any{
			"sshPassword": pass,
		},
	}

	// 1. Exec success and exit code propagation.
	res, err := SSHExec(ctx, target, driver.ExecRequest{Cmd: "hello-world"})
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Stdout, "exec:hello-world") {
		t.Fatalf("unexpected SSHExec result: %+v err=%v", res, err)
	}
	resFail, err := SSHExec(ctx, target, driver.ExecRequest{Cmd: "fail-now"})
	if err != nil || resFail.ExitCode != 7 || !strings.Contains(resFail.Stderr, "boom") {
		t.Fatalf("unexpected SSHExec failure result: %+v err=%v", resFail, err)
	}

	// 2. PTY + resize.
	ptySess, err := SSHOpenPTY(ctx, target, driver.PTYOptions{Rows: 24, Cols: 80})
	if err != nil {
		t.Fatalf("SSHOpenPTY: %v", err)
	}
	if err := ptySess.Resize(40, 120); err != nil {
		t.Fatalf("PTY Resize: %v", err)
	}
	for deadline := time.Now().Add(500 * time.Millisecond); !resized.Load() && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
	}
	if _, err := io.WriteString(ptySess, "quit\n"); err != nil {
		t.Fatalf("PTY Write: %v", err)
	}
	out, _ := io.ReadAll(ptySess)
	_ = ptySess.Close()
	// Others may still use a terminal that has just been closed.
	_ = ptySess.Wait()
	if _, err := io.WriteString(ptySess, "late\n"); err == nil {
		t.Error("writing to a closed terminal must fail")
	}
	if err := ptySess.Resize(10, 10); err == nil {
		t.Error("resizing a closed terminal must fail")
	}
	_ = ptySess.Close()
	if !strings.Contains(string(out), "echo:quit") || !resized.Load() {
		t.Fatalf("expected echo:quit and window-change, out=%q resized=%v", string(out), resized.Load())
	}

	// 3. SFTP TargetFS.
	sftpFS, err := NewSFTPFS(target)
	if err != nil {
		t.Fatalf("NewSFTPFS: %v", err)
	}
	targetFile := filepath.Join(root, "sub", "main.tf")
	if err := sftpFS.WriteFile(ctx, targetFile, []byte("resource \"null_resource\" \"x\" {}\n"), 0o644); err != nil {
		t.Fatalf("SFTP WriteFile: %v", err)
	}
	gotBytes, err := sftpFS.ReadFile(ctx, targetFile)
	if err != nil || !strings.Contains(string(gotBytes), "null_resource") {
		t.Fatalf("SFTP ReadFile: %q err=%v", string(gotBytes), err)
	}
	entries, err := sftpFS.List(ctx, filepath.Join(root, "sub"))
	if err != nil || len(entries) != 1 || entries[0].Name != "main.tf" {
		t.Fatalf("SFTP List: %+v err=%v", entries, err)
	}
	if _, err := sftpFS.ReadFile(ctx, "/etc/passwd"); err == nil || !strings.Contains(err.Error(), "escapes root") {
		t.Fatalf("expected SFTP path escape error, got %v", err)
	}
	if _, err := os.Stat(targetFile); err != nil {
		t.Fatalf("expected file on mock server disk: %v", err)
	}
}

// silentSSHServer accepts connections and never says anything. closed gets one value for each connection that the
// other side has closed.
func silentSSHServer(t *testing.T) (target driver.TargetEndpoint, closed chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	closed = make(chan struct{}, 10)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, _ = io.Copy(io.Discard, conn)
				_ = conn.Close()
				closed <- struct{}{}
			}()
		}
	}()
	return driver.TargetEndpoint{
		ID:        "vm",
		Transport: schema.TransportSpec{Type: "ssh", Host: "127.0.0.1", User: "u", Port: ln.Addr().(*net.TCPAddr).Port},
		Metadata:  map[string]any{"sshPassword": "p"},
	}, closed
}

func TestSilentSSHServerDoesNotBlock(t *testing.T) {
	for name, tc := range map[string]struct {
		limit  time.Duration // the caller's
		dial   time.Duration // the handshake's
		cancel bool
		want   error
	}{
		"caller's limit": {limit: 200 * time.Millisecond, dial: 15 * time.Second, want: context.DeadlineExceeded},
		"own limit":      {limit: time.Minute, dial: 200 * time.Millisecond, want: os.ErrDeadlineExceeded},
		"cancelled":      {limit: time.Minute, dial: 15 * time.Second, cancel: true, want: context.Canceled},
	} {
		t.Run(name, func(t *testing.T) {
			target, closed := silentSSHServer(t)
			cfg, err := parseSSHTargetConfig(target)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Timeout = tc.dial
			ctx, cancel := context.WithTimeout(t.Context(), tc.limit)
			defer cancel()
			if tc.cancel {
				time.AfterFunc(200*time.Millisecond, cancel)
			}
			start := time.Now()
			if _, err := dialSSH(ctx, cfg); !errors.Is(err, tc.want) {
				// The deadline of the connection and of the caller pass at the same moment.
				if tc.want != context.DeadlineExceeded || !errors.Is(err, os.ErrDeadlineExceeded) {
					t.Errorf("err = %v, want %v", err, tc.want)
				}
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("took %s", took)
			}
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Error("the connection is still open")
			}
		})
	}
}

func startCountingMockSSHServer(t *testing.T, rootDir string) (port int, pass string, conns *atomic.Int64, sftpOpens *atomic.Int64, closedConns *atomic.Int64, dropAllConns func()) {
	t.Helper()

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	conns = &atomic.Int64{}
	sftpOpens = &atomic.Int64{}
	closedConns = &atomic.Int64{}
	var resized atomic.Bool
	var mu sync.Mutex
	active := map[net.Conn]struct{}{}

	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if string(p) == "lab-pass" {
				return nil, nil
			}
			return nil, fmt.Errorf("bad password")
		},
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for c := range active {
			_ = c.Close()
		}
		mu.Unlock()
	})

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			mu.Lock()
			active[conn] = struct{}{}
			mu.Unlock()
			go func(c net.Conn) {
				defer func() {
					mu.Lock()
					delete(active, c)
					mu.Unlock()
					closedConns.Add(1)
				}()
				sConn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					_ = c.Close()
					return
				}
				defer sConn.Close()
				go ssh.DiscardRequests(reqs)
				for newChan := range chans {
					if newChan.ChannelType() != "session" {
						_ = newChan.Reject(ssh.UnknownChannelType, "unknown channel")
						continue
					}
					ch, requests, err := newChan.Accept()
					if err != nil {
						continue
					}
					go handleCountingMockSSHSession(ch, requests, rootDir, &resized, sftpOpens)
				}
			}(conn)
		}
	}()

	dropAllConns = func() {
		mu.Lock()
		list := make([]net.Conn, 0, len(active))
		for c := range active {
			list = append(list, c)
		}
		mu.Unlock()
		for _, c := range list {
			_ = c.Close()
		}
	}
	return ln.Addr().(*net.TCPAddr).Port, "lab-pass", conns, sftpOpens, closedConns, dropAllConns
}

func handleCountingMockSSHSession(ch ssh.Channel, requests <-chan *ssh.Request, rootDir string, resized *atomic.Bool, sftpOpens *atomic.Int64) {
	defer ch.Close()
	for req := range requests {
		if req.Type == "subsystem" && len(req.Payload) >= 4 {
			n := binary.BigEndian.Uint32(req.Payload[:4])
			if string(req.Payload[4:4+n]) == "sftp" {
				sftpOpens.Add(1)
			}
		}
		handleSingleMockSSHRequest(ch, req, rootDir, resized)
		if req.Type == "exec" || req.Type == "subsystem" {
			return
		}
	}
}

func handleSingleMockSSHRequest(ch ssh.Channel, req *ssh.Request, rootDir string, resized *atomic.Bool) {
	switch req.Type {
	case "pty-req":
		_ = req.Reply(true, nil)
	case "window-change":
		resized.Store(true)
		_ = req.Reply(true, nil)
	case "exec":
		if len(req.Payload) < 4 {
			_ = req.Reply(false, nil)
			return
		}
		cmdLen := binary.BigEndian.Uint32(req.Payload[:4])
		cmdStr := string(req.Payload[4 : 4+cmdLen])
		_ = req.Reply(true, nil)
		_, _ = io.WriteString(ch, "exec:"+cmdStr+"\n")
		var statusPayload [4]byte
		_, _ = ch.SendRequest("exit-status", false, statusPayload[:])
	case "subsystem":
		if len(req.Payload) >= 4 {
			n := binary.BigEndian.Uint32(req.Payload[:4])
			if string(req.Payload[4:4+n]) == "sftp" {
				_ = req.Reply(true, nil)
				srv, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(rootDir))
				if err == nil {
					_ = srv.Serve()
					_ = srv.Close()
				}
				return
			}
		}
		_ = req.Reply(false, nil)
	default:
		_ = req.Reply(false, nil)
	}
}

func TestSFTPFSReusesOneSSHConnection(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	port, pass, conns, sftpOpens, closedConns, dropAllConns := startCountingMockSSHServer(t, root)

	target := driver.TargetEndpoint{
		ID:   "vm1",
		Host: "127.0.0.1",
		Transport: schema.TransportSpec{
			Type: "ssh",
			Host: "127.0.0.1",
			User: "candidate",
			Port: port,
		},
		Capabilities: schema.TargetCapabilities{
			Terminal: true,
			Editor: &schema.EditorSpec{
				Enabled:  true,
				RootPath: root,
			},
		},
		Metadata: map[string]any{
			"sshPassword": pass,
		},
	}

	// 1. Pooled TerraformDriver reuses 1 SSH connection and 1 SFTP subsystem across FS + Exec calls.
	drv := NewTerraformDriver(t.TempDir())
	drv.mu.Lock()
	drv.sessions["sess-1"] = tfSession{
		Session: driver.SessionContext{SessionID: "sess-1"},
		Targets: []driver.TargetEndpoint{target},
	}
	drv.mu.Unlock()

	fs1, err := drv.FileSystem(ctx, target)
	if err != nil {
		t.Fatalf("FileSystem: %v", err)
	}
	fPath := filepath.Join(root, "hello.txt")
	if err := fs1.WriteFile(ctx, fPath, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	fs2, err := drv.FileSystem(ctx, target)
	if err != nil {
		t.Fatalf("FileSystem 2: %v", err)
	}
	if _, err := fs2.List(ctx, root); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := fs2.Stat(ctx, fPath); err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if data, err := fs2.ReadFile(ctx, fPath); err != nil || string(data) != "hello\n" {
		t.Fatalf("ReadFile: %q err=%v", string(data), err)
	}
	if res, err := drv.Exec(ctx, target, driver.ExecRequest{Cmd: "ping"}); err != nil || !strings.Contains(res.Stdout, "exec:ping") {
		t.Fatalf("Exec: %+v err=%v", res, err)
	}
	if conns.Load() != 1 || sftpOpens.Load() != 1 {
		t.Fatalf("expected 1 SSH conn and 1 SFTP subsystem, got conns=%d sftp=%d", conns.Load(), sftpOpens.Load())
	}

	// 2. Non-transport errors (missing directory) must not drop or redial the connection.
	if _, err := fs2.List(ctx, filepath.Join(root, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist, got %v", err)
	}
	if conns.Load() != 1 || sftpOpens.Load() != 1 {
		t.Fatalf("missing dir caused reconnect: conns=%d sftp=%d", conns.Load(), sftpOpens.Load())
	}

	// 3. Concurrent List calls share the same single connection.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fs, err := drv.FileSystem(ctx, target)
			if err != nil {
				errCh <- err
				return
			}
			if _, err := fs.List(ctx, root); err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent List error: %v", err)
	}
	if conns.Load() != 1 || sftpOpens.Load() != 1 {
		t.Fatalf("concurrent List opened extra connections: conns=%d sftp=%d", conns.Load(), sftpOpens.Load())
	}

	// 4. Dropped connection transparently redials once and is reused afterwards.
	dropAllConns()
	deadline := time.Now().Add(2 * time.Second)
	for closedConns.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := fs2.List(ctx, root); err != nil {
		t.Fatalf("List after drop: %v", err)
	}
	if _, err := fs2.List(ctx, root); err != nil {
		t.Fatalf("second List after drop: %v", err)
	}
	if conns.Load() != 2 || sftpOpens.Load() != 2 {
		t.Fatalf("expected single reconnect (2 conns, 2 sftp), got conns=%d sftp=%d", conns.Load(), sftpOpens.Load())
	}

	// 5. Teardown closes pooled connections for the session.
	if err := drv.Teardown(ctx, driver.SessionContext{SessionID: "sess-1"}, nil); err != nil {
		t.Fatalf("Teardown: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for closedConns.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if closedConns.Load() < 2 {
		t.Fatalf("expected Teardown to close pooled connection, closed=%d", closedConns.Load())
	}

	// 6. Standalone NewSFTPFS reuses 1 connection across calls and closes on Close().
	beforeConns := conns.Load()
	beforeSFTP := sftpOpens.Load()
	beforeClosed := closedConns.Load()
	standalone, err := NewSFTPFS(target)
	if err != nil {
		t.Fatalf("NewSFTPFS: %v", err)
	}
	if _, err := standalone.List(ctx, root); err != nil {
		t.Fatalf("standalone List 1: %v", err)
	}
	if _, err := standalone.List(ctx, root); err != nil {
		t.Fatalf("standalone List 2: %v", err)
	}
	if conns.Load()-beforeConns != 1 || sftpOpens.Load()-beforeSFTP != 1 {
		t.Fatalf("standalone NewSFTPFS did not reuse conn: delta conns=%d sftp=%d", conns.Load()-beforeConns, sftpOpens.Load()-beforeSFTP)
	}
	if err := standalone.Close(); err != nil {
		t.Fatalf("standalone Close: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for closedConns.Load() <= beforeClosed && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if closedConns.Load() <= beforeClosed {
		t.Fatalf("expected standalone Close to close connection, closed=%d before=%d", closedConns.Load(), beforeClosed)
	}
}
