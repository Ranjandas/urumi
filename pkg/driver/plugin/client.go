package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/driver/plugin/driverv1"
)

// GRPCClient adapts driverv1.DriverServiceClient to pkgdriver.Driver.
type GRPCClient struct {
	rpc driverv1.DriverServiceClient
}

func (c *GRPCClient) Metadata(ctx context.Context) (pkgdriver.DriverMetadata, error) {
	resp, err := c.rpc.Metadata(ctx, &driverv1.Empty{})
	if err != nil {
		return pkgdriver.DriverMetadata{}, err
	}
	return pkgdriver.DriverMetadata{
		Name:         resp.GetName(),
		Version:      resp.GetVersion(),
		Builtin:      false,
		Description:  resp.GetDescription(),
		Capabilities: resp.GetCapabilities(),
	}, nil
}

func (c *GRPCClient) Preflight(ctx context.Context, cfg pkgdriver.DriverConfig) ([]pkgdriver.PreflightResult, error) {
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	resp, err := c.rpc.Preflight(ctx, &driverv1.JSONPayload{Json: rawCfg})
	if err != nil {
		return nil, err
	}
	var out []pkgdriver.PreflightResult
	if err := json.Unmarshal(resp.GetJson(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *GRPCClient) Provision(ctx context.Context, session pkgdriver.SessionContext, cfg pkgdriver.DriverConfig, log pkgdriver.LogSink) (*pkgdriver.ProvisionResult, error) {
	rawSess, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	rawCfg, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	stream, err := c.rpc.Provision(ctx, &driverv1.ProvisionRequest{
		SessionJson: rawSess,
		ConfigJson:  rawCfg,
	})
	if err != nil {
		return nil, err
	}

	var result *pkgdriver.ProvisionResult
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch payload := ev.Event.(type) {
		case *driverv1.ProvisionEvent_LogLine:
			if log != nil {
				log(payload.LogLine)
			}
		case *driverv1.ProvisionEvent_ResultJson:
			var res pkgdriver.ProvisionResult
			if err := json.Unmarshal(payload.ResultJson, &res); err != nil {
				return nil, fmt.Errorf("decode provision result: %w", err)
			}
			result = &res
		}
	}
	if result == nil {
		return nil, errors.New("plugin provision stream ended without result payload")
	}
	return result, nil
}

func (c *GRPCClient) Status(ctx context.Context, session pkgdriver.SessionContext) (*pkgdriver.EnvironmentStatus, error) {
	rawSess, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	resp, err := c.rpc.Status(ctx, &driverv1.JSONPayload{Json: rawSess})
	if err != nil {
		return nil, err
	}
	var out pkgdriver.EnvironmentStatus
	if err := json.Unmarshal(resp.GetJson(), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *GRPCClient) Targets(ctx context.Context, session pkgdriver.SessionContext) ([]pkgdriver.TargetEndpoint, error) {
	rawSess, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	resp, err := c.rpc.Targets(ctx, &driverv1.JSONPayload{Json: rawSess})
	if err != nil {
		return nil, err
	}
	var out []pkgdriver.TargetEndpoint
	if err := json.Unmarshal(resp.GetJson(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *GRPCClient) Exec(ctx context.Context, target pkgdriver.TargetEndpoint, req pkgdriver.ExecRequest) (*pkgdriver.ExecResult, error) {
	rawTarget, err := json.Marshal(target)
	if err != nil {
		return nil, err
	}
	rawReq, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	resp, err := c.rpc.Exec(ctx, &driverv1.ExecRequest{
		TargetJson:  rawTarget,
		RequestJson: rawReq,
	})
	if err != nil {
		return nil, err
	}
	return &pkgdriver.ExecResult{
		Stdout:   resp.GetStdout(),
		Stderr:   resp.GetStderr(),
		ExitCode: int(resp.GetExitCode()),
	}, nil
}

func (c *GRPCClient) OpenPTY(ctx context.Context, target pkgdriver.TargetEndpoint, opts pkgdriver.PTYOptions) (pkgdriver.PTYSession, error) {
	rawTarget, err := json.Marshal(target)
	if err != nil {
		return nil, err
	}
	rawOpts, err := json.Marshal(opts)
	if err != nil {
		return nil, err
	}
	stream, err := c.rpc.OpenPTY(ctx)
	if err != nil {
		return nil, err
	}
	if err := stream.Send(&driverv1.PTYClientFrame{
		Frame: &driverv1.PTYClientFrame_Open{
			Open: &driverv1.PTYOpen{
				TargetJson:  rawTarget,
				OptionsJson: rawOpts,
			},
		},
	}); err != nil {
		return nil, err
	}

	pr, pw := io.Pipe()
	sess := &grpcPTYSession{
		stream: stream,
		pr:     pr,
		pw:     pw,
		doneCh: make(chan struct{}),
	}
	go sess.readLoop()
	return sess, nil
}

func (c *GRPCClient) FileSystem(_ context.Context, target pkgdriver.TargetEndpoint) (pkgdriver.TargetFS, error) {
	rawTarget, err := json.Marshal(target)
	if err != nil {
		return nil, err
	}
	return &grpcTargetFS{
		rpc:       c.rpc,
		rawTarget: rawTarget,
	}, nil
}

func (c *GRPCClient) Teardown(ctx context.Context, session pkgdriver.SessionContext, log pkgdriver.LogSink) error {
	rawSess, err := json.Marshal(session)
	if err != nil {
		return err
	}
	stream, err := c.rpc.Teardown(ctx, &driverv1.JSONPayload{Json: rawSess})
	if err != nil {
		return err
	}
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if log != nil && ev.GetLine() != "" {
			log(ev.GetLine())
		}
	}
}

func (c *GRPCClient) DiscoverOrphans(ctx context.Context) ([]pkgdriver.OrphanResource, error) {
	resp, err := c.rpc.DiscoverOrphans(ctx, &driverv1.Empty{})
	if err != nil {
		return nil, err
	}
	var out []pkgdriver.OrphanResource
	if err := json.Unmarshal(resp.GetJson(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

type grpcPTYSession struct {
	stream    driverv1.DriverService_OpenPTYClient
	pr        *io.PipeReader
	pw        *io.PipeWriter
	sendMu    sync.Mutex
	closeOnce sync.Once
	doneCh    chan struct{}
	waitErr   error
}

func (s *grpcPTYSession) readLoop() {
	defer close(s.doneCh)
	defer func() { _ = s.pw.Close() }()

	for {
		frame, err := s.stream.Recv()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				s.waitErr = err
			}
			return
		}
		switch payload := frame.Frame.(type) {
		case *driverv1.PTYServerFrame_Stdout:
			if len(payload.Stdout) > 0 {
				if _, wErr := s.pw.Write(payload.Stdout); wErr != nil {
					return
				}
			}
		case *driverv1.PTYServerFrame_ExitedError:
			if payload.ExitedError != "" {
				s.waitErr = errors.New(payload.ExitedError)
			}
			return
		case *driverv1.PTYServerFrame_Exited:
			return
		}
	}
}

func (s *grpcPTYSession) Read(p []byte) (int, error) {
	return s.pr.Read(p)
}

func (s *grpcPTYSession) Write(p []byte) (int, error) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	chunk := make([]byte, len(p))
	copy(chunk, p)
	if err := s.stream.Send(&driverv1.PTYClientFrame{
		Frame: &driverv1.PTYClientFrame_Stdin{Stdin: chunk},
	}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *grpcPTYSession) Resize(rows, cols uint16) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	return s.stream.Send(&driverv1.PTYClientFrame{
		Frame: &driverv1.PTYClientFrame_Resize{
			Resize: &driverv1.PTYResize{Rows: uint32(rows), Cols: uint32(cols)},
		},
	})
}

func (s *grpcPTYSession) Close() error {
	s.closeOnce.Do(func() {
		s.sendMu.Lock()
		_ = s.stream.Send(&driverv1.PTYClientFrame{
			Frame: &driverv1.PTYClientFrame_Close{Close: true},
		})
		_ = s.stream.CloseSend()
		s.sendMu.Unlock()
		_ = s.pr.Close()
	})
	return nil
}

func (s *grpcPTYSession) Wait() error {
	<-s.doneCh
	return s.waitErr
}

type grpcTargetFS struct {
	rpc       driverv1.DriverServiceClient
	rawTarget []byte
}

func (f *grpcTargetFS) List(ctx context.Context, path string) ([]pkgdriver.FileEntry, error) {
	resp, err := f.rpc.FSList(ctx, &driverv1.FSPathRequest{
		TargetJson: f.rawTarget,
		Path:       path,
	})
	if err != nil {
		return nil, err
	}
	var out []pkgdriver.FileEntry
	if err := json.Unmarshal(resp.GetJson(), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (f *grpcTargetFS) Stat(ctx context.Context, path string) (*pkgdriver.FileStat, error) {
	resp, err := f.rpc.FSStat(ctx, &driverv1.FSPathRequest{
		TargetJson: f.rawTarget,
		Path:       path,
	})
	if err != nil {
		return nil, err
	}
	var out pkgdriver.FileStat
	if err := json.Unmarshal(resp.GetJson(), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (f *grpcTargetFS) ReadFile(ctx context.Context, path string) ([]byte, error) {
	resp, err := f.rpc.FSReadFile(ctx, &driverv1.FSPathRequest{
		TargetJson: f.rawTarget,
		Path:       path,
	})
	if err != nil {
		return nil, err
	}
	return resp.GetData(), nil
}

func (f *grpcTargetFS) WriteFile(ctx context.Context, path string, data []byte, perm uint32) error {
	_, err := f.rpc.FSWriteFile(ctx, &driverv1.FSWriteRequest{
		TargetJson: f.rawTarget,
		Path:       path,
		Data:       data,
		Perm:       perm,
	})
	return err
}

func (f *grpcTargetFS) MkdirAll(ctx context.Context, path string) error {
	_, err := f.rpc.FSMkdirAll(ctx, &driverv1.FSPathRequest{
		TargetJson: f.rawTarget,
		Path:       path,
	})
	return err
}

func (f *grpcTargetFS) Remove(ctx context.Context, path string) error {
	_, err := f.rpc.FSRemove(ctx, &driverv1.FSPathRequest{
		TargetJson: f.rawTarget,
		Path:       path,
	})
	return fsError(err)
}

func (f *grpcTargetFS) Rename(ctx context.Context, from, to string) error {
	_, err := f.rpc.FSRename(ctx, &driverv1.FSRenameRequest{
		TargetJson: f.rawTarget,
		From:       from,
		To:         to,
	})
	return fsError(err)
}

// fsError turns the status of a file call back into the error the plugin returned.
func fsError(err error) error {
	st, ok := status.FromError(err)
	if err == nil || !ok {
		return err
	}
	switch st.Code() {
	case codes.NotFound:
		return fmt.Errorf("%s: %w", st.Message(), os.ErrNotExist)
	case codes.AlreadyExists:
		return fmt.Errorf("%s: %w", st.Message(), os.ErrExist)
	case codes.PermissionDenied:
		return fmt.Errorf("%s: %w", st.Message(), os.ErrPermission)
	case codes.FailedPrecondition:
		return pkgdriver.ErrRootPath
	case codes.Unimplemented:
		return errors.New("this driver cannot delete or rename files. Use the terminal instead")
	}
	return errors.New(st.Message())
}
