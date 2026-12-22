package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ranjandas/urumi/pkg/driver"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type sshTargetConfig struct {
	Addr          string
	User          string
	Password      string
	PrivateKeyPEM string
	Timeout       time.Duration
	target        driver.TargetEndpoint
}

func parseSSHTargetConfig(target driver.TargetEndpoint) (sshTargetConfig, error) {
	host := target.PublicHost
	if host == "" {
		host = target.Host
	}
	if host == "" {
		host = target.Transport.Host
	}
	if host == "" {
		return sshTargetConfig{}, fmt.Errorf("ssh target %q missing host", target.ID)
	}

	port := target.Transport.Port
	if port == 0 && target.Ports != nil {
		if p, ok := target.Ports["ssh"]; ok && p > 0 {
			port = p
		}
	}
	if port == 0 {
		port = 22
	}

	user := target.Transport.User
	if user == "" && target.Metadata != nil {
		if u, ok := target.Metadata["sshUser"].(string); ok {
			user = u
		}
	}
	if user == "" {
		user = "root"
	}

	var password, privKey string
	if target.Metadata != nil {
		if pw, ok := target.Metadata["sshPassword"].(string); ok {
			password = pw
		}
		if pk, ok := target.Metadata["sshPrivateKey"].(string); ok {
			privKey = pk
		}
		if pkPath, ok := target.Metadata["sshKeyPath"].(string); ok && pkPath != "" && privKey == "" {
			if raw, err := os.ReadFile(pkPath); err == nil {
				privKey = string(raw)
			}
		}
	}

	return sshTargetConfig{
		Addr:          net.JoinHostPort(host, strconv.Itoa(port)),
		User:          user,
		Password:      password,
		PrivateKeyPEM: privKey,
		Timeout:       15 * time.Second,
		target:        target,
	}, nil
}

func dialSSH(ctx context.Context, cfg sshTargetConfig) (*ssh.Client, error) {
	var auths []ssh.AuthMethod
	if cfg.PrivateKeyPEM != "" {
		signer, err := ssh.ParsePrivateKey([]byte(cfg.PrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("parse ssh private key: %w", err)
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		auths = append(auths, ssh.Password(cfg.Password))
	}
	if len(auths) == 0 {
		return nil, fmt.Errorf("no ssh auth method configured for %s@%s", cfg.User, cfg.Addr)
	}

	// The handshake reports this error only as text, so keep the original.
	var hostKeyErr error
	sshCfg := &ssh.ClientConfig{
		User: cfg.User,
		Auth: auths,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			hostKeyErr = checkHostKey(cfg.target, cfg.Addr, key)
			return hostKeyErr
		},
		Timeout: cfg.Timeout,
	}

	d := net.Dialer{Timeout: cfg.Timeout}
	conn, err := d.DialContext(ctx, "tcp", cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("dial ssh %s: %w", cfg.Addr, err)
	}
	// A machine that is still starting may accept the connection and then say nothing. ssh.NewClientConn has no
	// limit of its own, so the connection gets one until the handshake is done.
	stopOnCancel := closeOnCancel(ctx, conn)
	deadline := time.Now().Add(cfg.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	c, chans, reqs, err := ssh.NewClientConn(conn, cfg.Addr, sshCfg)
	stopOnCancel()
	if err == nil {
		err = conn.SetDeadline(time.Time{})
	}
	if err != nil || ctx.Err() != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("ssh handshake %s: %w", cfg.Addr, ctx.Err())
		}
		if hostKeyErr != nil {
			return nil, hostKeyErr
		}
		return nil, fmt.Errorf("ssh handshake %s: %w", cfg.Addr, err)
	}
	return ssh.NewClient(c, chans, reqs), nil
}

// closeOnCancel closes c when ctx is cancelled, which ends whatever waits on it. Call the returned function when
// the wait is over.
func closeOnCancel(ctx context.Context, c io.Closer) (stop func() bool) {
	return context.AfterFunc(ctx, func() { _ = c.Close() })
}

// SSHExec executes a non-interactive command over SSH.
func SSHExec(ctx context.Context, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	execCtx := ctx
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	cfg, err := parseSSHTargetConfig(target)
	if err != nil {
		return nil, err
	}
	client, err := dialSSH(execCtx, cfg)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	stopOnCancel := closeOnCancel(execCtx, client)
	sess, err := client.NewSession()
	stopOnCancel()
	if err != nil {
		return nil, fmt.Errorf("ssh new session: %w", err)
	}
	defer sess.Close()

	cmdLine := req.Cmd
	if len(req.Args) > 0 {
		quoted := make([]string, 0, len(req.Args)+1)
		quoted = append(quoted, shellQuote(req.Cmd))
		for _, a := range req.Args {
			quoted = append(quoted, shellQuote(a))
		}
		cmdLine = strings.Join(quoted, " ")
	}
	var prefix []string
	for k, v := range req.Env {
		prefix = append(prefix, fmt.Sprintf("export %s=%s;", k, shellQuote(v)))
	}
	workdir := req.Workdir
	if workdir == "" {
		workdir = target.Transport.Workdir
	}
	if workdir != "" {
		prefix = append(prefix, fmt.Sprintf("cd %s &&", shellQuote(workdir)))
	}
	if len(prefix) > 0 {
		cmdLine = strings.Join(prefix, " ") + " " + cmdLine
	}

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(cmdLine)
	}()

	var runErr error
	select {
	case <-execCtx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		runErr = execCtx.Err()
	case runErr = <-done:
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *ssh.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitStatus()
			runErr = nil
		}
	}
	return &driver.ExecResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: exitCode,
	}, runErr
}

// SSHPtySession implements driver.PTYSession over an SSH channel.
type SSHPtySession struct {
	closeOnce sync.Once
	client    *ssh.Client
	sess      *ssh.Session
	stdin     io.WriteCloser
	stdout    io.Reader
}

// SSHOpenPTY opens an interactive shell PTY over SSH.
func SSHOpenPTY(ctx context.Context, target driver.TargetEndpoint, opts driver.PTYOptions) (driver.PTYSession, error) {
	cfg, err := parseSSHTargetConfig(target)
	if err != nil {
		return nil, err
	}
	client, err := dialSSH(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer closeOnCancel(ctx, client)()

	sess, err := client.NewSession()
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("ssh new session: %w", err)
	}

	rows := int(opts.Rows)
	cols := int(opts.Cols)
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, fmt.Errorf("ssh request pty: %w", err)
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return nil, err
	}
	sess.Stderr = sess.Stdout

	shell := opts.Shell
	if len(shell) == 0 {
		shell = target.Transport.Shell
	}
	if len(shell) > 0 {
		if err := sess.Start(strings.Join(shell, " ")); err != nil {
			_ = sess.Close()
			_ = client.Close()
			return nil, fmt.Errorf("ssh start shell: %w", err)
		}
	} else {
		if err := sess.Shell(); err != nil {
			_ = sess.Close()
			_ = client.Close()
			return nil, fmt.Errorf("ssh shell: %w", err)
		}
	}

	return &SSHPtySession{
		client: client,
		sess:   sess,
		stdin:  stdin,
		stdout: stdout,
	}, nil
}

func (s *SSHPtySession) Read(p []byte) (int, error) {
	return s.stdout.Read(p)
}

func (s *SSHPtySession) Write(p []byte) (int, error) {
	return s.stdin.Write(p)
}

func (s *SSHPtySession) Resize(rows, cols uint16) error {
	return s.sess.WindowChange(int(rows), int(cols))
}

func (s *SSHPtySession) Wait() error {
	return s.sess.Wait()
}

// Close ends the terminal. Other calls may be running or come later, so the fields stay set: the
// connection makes those calls fail.
func (s *SSHPtySession) Close() error {
	var err error
	s.closeOnce.Do(func() {
		_ = s.stdin.Close()
		_ = s.sess.Close()
		err = s.client.Close()
	})
	return err
}

// SFTPFS implements root-jailed TargetFS over SFTP.
type SFTPFS struct {
	target driver.TargetEndpoint
	root   string
}

// NewSFTPFS constructs a TargetFS backed by SFTP.
func NewSFTPFS(target driver.TargetEndpoint) (*SFTPFS, error) {
	if _, err := parseSSHTargetConfig(target); err != nil {
		return nil, err
	}
	root := "/"
	if target.Capabilities.Editor != nil && target.Capabilities.Editor.RootPath != "" {
		root = target.Capabilities.Editor.RootPath
	}
	return &SFTPFS{target: target, root: filepath.ToSlash(filepath.Clean(root))}, nil
}

func (fs *SFTPFS) withClient(ctx context.Context, fn func(*sftp.Client) error) error {
	cfg, err := parseSSHTargetConfig(fs.target)
	if err != nil {
		return err
	}
	sshClient, err := dialSSH(ctx, cfg)
	if err != nil {
		return err
	}
	defer sshClient.Close()
	defer closeOnCancel(ctx, sshClient)()

	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		return fmt.Errorf("sftp client: %w", err)
	}
	defer sftpClient.Close()
	return fn(sftpClient)
}

func (fs *SFTPFS) resolve(reqPath string) (string, error) {
	if reqPath == "" || reqPath == "." || reqPath == "/" {
		return fs.root, nil
	}
	if strings.HasPrefix(reqPath, "/") {
		cleaned := filepath.ToSlash(filepath.Clean(reqPath))
		if fs.root == "/" || cleaned == fs.root || strings.HasPrefix(cleaned, strings.TrimSuffix(fs.root, "/")+"/") {
			return cleaned, nil
		}
		return "", fmt.Errorf("path %q escapes root %q", reqPath, fs.root)
	}
	joined := filepath.ToSlash(filepath.Clean(filepath.Join(fs.root, reqPath)))
	if fs.root != "/" && joined != fs.root && !strings.HasPrefix(joined, strings.TrimSuffix(fs.root, "/")+"/") {
		return "", fmt.Errorf("path %q escapes root %q", reqPath, fs.root)
	}
	return joined, nil
}

func (fs *SFTPFS) List(ctx context.Context, path string) ([]driver.FileEntry, error) {
	p, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	var out []driver.FileEntry
	err = fs.withClient(ctx, func(c *sftp.Client) error {
		infos, err := c.ReadDir(p)
		if err != nil {
			return err
		}
		out = make([]driver.FileEntry, 0, len(infos))
		for _, info := range infos {
			out = append(out, driver.FileEntry{
				Name:  info.Name(),
				Path:  filepath.ToSlash(filepath.Join(p, info.Name())),
				IsDir: info.IsDir(),
				Size:  info.Size(),
				Mode:  fmt.Sprintf("%04o", info.Mode().Perm()),
				ModAt: info.ModTime().UTC(),
			})
		}
		return nil
	})
	return out, err
}

func (fs *SFTPFS) Stat(ctx context.Context, path string) (*driver.FileStat, error) {
	p, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	var st *driver.FileStat
	err = fs.withClient(ctx, func(c *sftp.Client) error {
		info, err := c.Stat(p)
		if err != nil {
			return err
		}
		st = &driver.FileStat{
			Path:  p,
			IsDir: info.IsDir(),
			Size:  info.Size(),
			Mode:  fmt.Sprintf("%04o", info.Mode().Perm()),
			ModAt: info.ModTime().UTC(),
		}
		return nil
	})
	return st, err
}

func (fs *SFTPFS) ReadFile(ctx context.Context, path string) ([]byte, error) {
	p, err := fs.resolve(path)
	if err != nil {
		return nil, err
	}
	var data []byte
	err = fs.withClient(ctx, func(c *sftp.Client) error {
		info, err := c.Stat(p)
		if err != nil {
			return err
		}
		if err := checkRegular(info, p); err != nil {
			return err
		}
		f, err := c.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		data, err = readLimited(f, p)
		return err
	})
	return data, err
}

func (fs *SFTPFS) WriteFile(ctx context.Context, path string, data []byte, perm uint32) error {
	p, err := fs.resolve(path)
	if err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o644
	}
	return fs.withClient(ctx, func(c *sftp.Client) error {
		if err := c.MkdirAll(filepath.ToSlash(filepath.Dir(p))); err != nil {
			return err
		}
		f, err := c.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Chmod(os.FileMode(perm)); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	})
}

func (fs *SFTPFS) MkdirAll(ctx context.Context, path string) error {
	p, err := fs.resolve(path)
	if err != nil {
		return err
	}
	return fs.withClient(ctx, func(c *sftp.Client) error {
		return c.MkdirAll(p)
	})
}

// Remove deletes a file, or a directory with everything in it.
func (fs *SFTPFS) Remove(ctx context.Context, path string) error {
	p, err := fs.resolve(path)
	if err != nil {
		return err
	}
	if p == fs.root {
		return driver.ErrRootPath
	}
	return fs.withClient(ctx, func(c *sftp.Client) error {
		info, err := c.Lstat(p)
		if err != nil {
			return err
		}
		if info.IsDir() {
			return c.RemoveAll(p)
		}
		return c.Remove(p)
	})
}

// Rename moves a file or directory. It does not replace one that is already there.
func (fs *SFTPFS) Rename(ctx context.Context, from, to string) error {
	src, err := fs.resolve(from)
	if err != nil {
		return err
	}
	dst, err := fs.resolve(to)
	if err != nil {
		return err
	}
	if src == fs.root || dst == fs.root {
		return driver.ErrRootPath
	}
	return fs.withClient(ctx, func(c *sftp.Client) error {
		if _, err := c.Lstat(src); err != nil {
			return err
		}
		if _, err := c.Lstat(dst); err == nil {
			return fmt.Errorf("%q already exists: %w", to, os.ErrExist)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := c.MkdirAll(filepath.ToSlash(filepath.Dir(dst))); err != nil {
			return err
		}
		return c.Rename(src, dst)
	})
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}
