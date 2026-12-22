package driver

import (
	"bytes"
	"context"
	"crypto/sha256"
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

const sshPoolIdleTimeout = 2 * time.Minute

type sshPoolKey struct {
	addr        string
	user        string
	authHash    [32]byte
	targetID    string
	hostKeyFile string
	hostKeyID   string
	promisedKey string
}

func makeSSHPoolKey(cfg sshTargetConfig) sshPoolKey {
	promised, _ := cfg.target.Metadata[metaHostKey].(string)
	hkFile := hostKeyFile(cfg.target)
	return sshPoolKey{
		addr:        cfg.Addr,
		user:        cfg.User,
		authHash:    sha256.Sum256([]byte(cfg.Password + "\x00" + cfg.PrivateKeyPEM)),
		targetID:    cfg.target.ID,
		hostKeyFile: hkFile,
		hostKeyID:   hostKeyID(cfg.target, cfg.Addr),
		promisedKey: promised,
	}
}

type sshPool struct {
	mu          sync.Mutex
	entries     map[sshPoolKey]*sshPoolEntry
	closed      bool
	idleTimeout time.Duration
}

func newSSHPool() *sshPool {
	return &sshPool{
		entries:     make(map[sshPoolKey]*sshPoolEntry),
		idleTimeout: sshPoolIdleTimeout,
	}
}

func (p *sshPool) get(cfg sshTargetConfig) (*sshPoolEntry, error) {
	key := makeSSHPoolKey(cfg)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, errors.New("ssh connection pool is closed")
	}
	if entry, ok := p.entries[key]; ok {
		return entry, nil
	}
	entry := &sshPoolEntry{key: key, pool: p}
	p.entries[key] = entry
	return entry, nil
}

func (p *sshPool) closeTarget(target driver.TargetEndpoint) {
	hkFile := hostKeyFile(target)
	var toClose []*sshPoolEntry
	p.mu.Lock()
	for k, e := range p.entries {
		if k.targetID == target.ID && k.hostKeyFile == hkFile {
			delete(p.entries, k)
			toClose = append(toClose, e)
		}
	}
	p.mu.Unlock()
	for _, e := range toClose {
		e.close()
	}
}

func (p *sshPool) Close() error {
	p.mu.Lock()
	p.closed = true
	toClose := make([]*sshPoolEntry, 0, len(p.entries))
	for _, e := range p.entries {
		toClose = append(toClose, e)
	}
	clear(p.entries)
	p.mu.Unlock()
	for _, e := range toClose {
		e.close()
	}
	return nil
}

type sshPoolEntry struct {
	key        sshPoolKey
	pool       *sshPool
	dialMu     sync.Mutex
	mu         sync.Mutex
	sshClient  *ssh.Client
	sftpClient *sftp.Client
	inUse      int
	idleTimer  *time.Timer
	idleGen    uint64
	closed     bool
}

func (e *sshPoolEntry) stopIdleLocked() {
	e.idleGen++
	if e.idleTimer != nil {
		e.idleTimer.Stop()
		e.idleTimer = nil
	}
}

func (e *sshPoolEntry) releaseOnce() func() {
	var once sync.Once
	return func() {
		once.Do(e.release)
	}
}

func (e *sshPoolEntry) release() {
	e.mu.Lock()
	e.inUse--
	if e.inUse == 0 && !e.closed && (e.sshClient != nil || e.sftpClient != nil) {
		e.stopIdleLocked()
		gen := e.idleGen
		timeout := e.pool.idleTimeout
		if timeout <= 0 {
			timeout = sshPoolIdleTimeout
		}
		e.idleTimer = time.AfterFunc(timeout, func() {
			e.closeIfIdle(gen)
		})
	}
	e.mu.Unlock()
}

func (e *sshPoolEntry) closeIfIdle(gen uint64) {
	e.mu.Lock()
	if e.closed || e.inUse > 0 || e.idleGen != gen {
		e.mu.Unlock()
		return
	}
	sftpC := e.sftpClient
	sshC := e.sshClient
	e.sftpClient = nil
	e.sshClient = nil
	e.idleTimer = nil
	e.idleGen++
	e.mu.Unlock()
	if sftpC != nil {
		_ = sftpC.Close()
	}
	if sshC != nil {
		_ = sshC.Close()
	}
}

func (e *sshPoolEntry) dropClient(target *ssh.Client) {
	e.mu.Lock()
	if e.sshClient != target {
		e.mu.Unlock()
		return
	}
	sftpC := e.sftpClient
	sshC := e.sshClient
	e.sftpClient = nil
	e.sshClient = nil
	e.stopIdleLocked()
	e.mu.Unlock()
	if sftpC != nil {
		_ = sftpC.Close()
	}
	if sshC != nil {
		_ = sshC.Close()
	}
}

func (e *sshPoolEntry) close() {
	e.mu.Lock()
	e.closed = true
	sftpC := e.sftpClient
	sshC := e.sshClient
	e.sftpClient = nil
	e.sshClient = nil
	e.stopIdleLocked()
	e.mu.Unlock()
	if sftpC != nil {
		_ = sftpC.Close()
	}
	if sshC != nil {
		_ = sshC.Close()
	}
}

func (e *sshPoolEntry) acquireSSH(ctx context.Context, cfg sshTargetConfig) (*ssh.Client, bool, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, false, nil, err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, false, nil, errors.New("ssh connection closed")
	}
	if e.sshClient != nil {
		e.stopIdleLocked()
		e.inUse++
		c := e.sshClient
		e.mu.Unlock()
		return c, true, e.releaseOnce(), nil
	}
	e.mu.Unlock()

	e.dialMu.Lock()
	defer e.dialMu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, false, nil, err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, false, nil, errors.New("ssh connection closed")
	}
	if e.sshClient != nil {
		e.stopIdleLocked()
		e.inUse++
		c := e.sshClient
		e.mu.Unlock()
		return c, true, e.releaseOnce(), nil
	}
	e.mu.Unlock()

	c, err := dialSSH(ctx, cfg)
	if err != nil {
		return nil, false, nil, err
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		_ = c.Close()
		return nil, false, nil, errors.New("ssh connection closed")
	}
	e.stopIdleLocked()
	e.sshClient = c
	e.inUse++
	e.mu.Unlock()

	go func(client *ssh.Client) {
		_ = client.Wait()
		e.dropClient(client)
	}(c)

	return c, false, e.releaseOnce(), nil
}

func (e *sshPoolEntry) acquireSFTP(ctx context.Context, cfg sshTargetConfig) (*ssh.Client, *sftp.Client, bool, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, false, nil, err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, nil, false, nil, errors.New("ssh connection closed")
	}
	if e.sshClient != nil && e.sftpClient != nil {
		e.stopIdleLocked()
		e.inUse++
		sshC, sftpC := e.sshClient, e.sftpClient
		e.mu.Unlock()
		return sshC, sftpC, true, e.releaseOnce(), nil
	}
	e.mu.Unlock()

	e.dialMu.Lock()
	defer e.dialMu.Unlock()

	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, false, nil, err
		}
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			return nil, nil, false, nil, errors.New("ssh connection closed")
		}
		if e.sshClient != nil && e.sftpClient != nil {
			e.stopIdleLocked()
			e.inUse++
			sshC, sftpC := e.sshClient, e.sftpClient
			e.mu.Unlock()
			return sshC, sftpC, true, e.releaseOnce(), nil
		}
		sshC := e.sshClient
		e.mu.Unlock()

		reusedSSH := sshC != nil
		if sshC == nil {
			c, err := dialSSH(ctx, cfg)
			if err != nil {
				return nil, nil, false, nil, err
			}
			e.mu.Lock()
			if e.closed {
				e.mu.Unlock()
				_ = c.Close()
				return nil, nil, false, nil, errors.New("ssh connection closed")
			}
			e.stopIdleLocked()
			e.sshClient = c
			sshC = c
			e.mu.Unlock()

			go func(client *ssh.Client) {
				_ = client.Wait()
				e.dropClient(client)
			}(c)
		}

		stopOnCancel := context.AfterFunc(ctx, func() { e.dropClient(sshC) })
		sftpC, err := sftp.NewClient(sshC)
		stopOnCancel()
		if err != nil {
			e.dropClient(sshC)
			if ctx.Err() != nil {
				return nil, nil, false, nil, fmt.Errorf("sftp client: %w", ctx.Err())
			}
			if reusedSSH && attempt == 0 {
				continue
			}
			return nil, nil, false, nil, fmt.Errorf("sftp client: %w", err)
		}

		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			_ = sftpC.Close()
			return nil, nil, false, nil, errors.New("ssh connection closed")
		}
		if e.sshClient != sshC {
			e.mu.Unlock()
			_ = sftpC.Close()
			if attempt == 0 && ctx.Err() == nil {
				continue
			}
			return nil, nil, false, nil, errors.New("ssh connection closed while opening sftp session")
		}
		e.stopIdleLocked()
		e.sftpClient = sftpC
		e.inUse++
		e.mu.Unlock()
		return sshC, sftpC, reusedSSH, e.releaseOnce(), nil
	}
	return nil, nil, false, nil, errors.New("failed to open sftp session")
}

func isSSHTransportErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sftp.ErrSSHFxConnectionLost) ||
		errors.Is(err, sftp.ErrSSHFxNoConnection) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var statusErr *sftp.StatusError
	if errors.As(err, &statusErr) {
		code := statusErr.FxCode()
		return code == sftp.ErrSSHFxConnectionLost || code == sftp.ErrSSHFxNoConnection
	}
	return false
}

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

	return sshExecOnClient(execCtx, client, target, req)
}

func sshExecWithPool(ctx context.Context, target driver.TargetEndpoint, req driver.ExecRequest, pool *sshPool) (*driver.ExecResult, error) {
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
	entry, err := pool.get(cfg)
	if err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		client, reused, release, err := entry.acquireSSH(execCtx, cfg)
		if err != nil {
			return nil, err
		}
		stopOnCancel := context.AfterFunc(execCtx, func() { entry.dropClient(client) })
		sess, err := client.NewSession()
		stopOnCancel()
		if err != nil {
			release()
			entry.dropClient(client)
			if reused && attempt == 0 && execCtx.Err() == nil {
				continue
			}
			return nil, fmt.Errorf("ssh new session: %w", err)
		}
		res, runErr := sshExecOnSession(execCtx, sess, target, req)
		release()
		return res, runErr
	}
	return nil, errors.New("ssh exec failed")
}

func sshExecOnClient(execCtx context.Context, client *ssh.Client, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
	stopOnCancel := closeOnCancel(execCtx, client)
	sess, err := client.NewSession()
	stopOnCancel()
	if err != nil {
		return nil, fmt.Errorf("ssh new session: %w", err)
	}
	return sshExecOnSession(execCtx, sess, target, req)
}

func sshExecOnSession(execCtx context.Context, sess *ssh.Session, target driver.TargetEndpoint, req driver.ExecRequest) (*driver.ExecResult, error) {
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
		_ = sess.Close()
		<-done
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

// SFTPFS implements root-jailed TargetFS over SFTP, reusing one pooled SSH/SFTP connection.
type SFTPFS struct {
	target   driver.TargetEndpoint
	root     string
	pool     *sshPool
	ownsPool bool
}

// NewSFTPFS constructs a TargetFS backed by SFTP with its own connection pool.
func NewSFTPFS(target driver.TargetEndpoint) (*SFTPFS, error) {
	return newSFTPFS(target, newSSHPool(), true)
}

func newSFTPFSWithPool(target driver.TargetEndpoint, pool *sshPool) (*SFTPFS, error) {
	return newSFTPFS(target, pool, false)
}

func newSFTPFS(target driver.TargetEndpoint, pool *sshPool, ownsPool bool) (*SFTPFS, error) {
	if _, err := parseSSHTargetConfig(target); err != nil {
		return nil, err
	}
	root := "/"
	if target.Capabilities.Editor != nil && target.Capabilities.Editor.RootPath != "" {
		root = target.Capabilities.Editor.RootPath
	}
	return &SFTPFS{
		target:   target,
		root:     filepath.ToSlash(filepath.Clean(root)),
		pool:     pool,
		ownsPool: ownsPool,
	}, nil
}

// Close closes the underlying SSH connection if this SFTPFS owns its pool.
func (fs *SFTPFS) Close() error {
	if fs.ownsPool && fs.pool != nil {
		return fs.pool.Close()
	}
	return nil
}

func runSFTPWithContext(ctx context.Context, sftpC *sftp.Client, sshC *ssh.Client, entry *sshPoolEntry, fn func(*sftp.Client) error) error {
	done := make(chan error, 1)
	go func() {
		done <- fn(sftpC)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		entry.dropClient(sshC)
		<-done
		return ctx.Err()
	}
}

func (fs *SFTPFS) withClient(ctx context.Context, fn func(*sftp.Client) error) error {
	cfg, err := parseSSHTargetConfig(fs.target)
	if err != nil {
		return err
	}
	entry, err := fs.pool.get(cfg)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		sshC, sftpC, reused, release, err := entry.acquireSFTP(ctx, cfg)
		if err != nil {
			return err
		}
		opErr := runSFTPWithContext(ctx, sftpC, sshC, entry, fn)
		release()
		if opErr != nil && isSSHTransportErr(opErr) {
			entry.dropClient(sshC)
			if reused && attempt == 0 && ctx.Err() == nil {
				continue
			}
		}
		return opErr
	}
	return errors.New("sftp operation failed")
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
