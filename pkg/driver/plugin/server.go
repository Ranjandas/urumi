package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pkgdriver "github.com/Ranjandas/urumi/pkg/driver"
	"github.com/Ranjandas/urumi/pkg/driver/plugin/driverv1"
)

type grpcServer struct {
	driverv1.UnimplementedDriverServiceServer
	impl pkgdriver.Driver
}

func (s *grpcServer) Metadata(ctx context.Context, _ *driverv1.Empty) (*driverv1.MetadataResponse, error) {
	meta, err := s.impl.Metadata(ctx)
	if err != nil {
		return nil, err
	}
	return &driverv1.MetadataResponse{
		Name:         meta.Name,
		Version:      meta.Version,
		Builtin:      meta.Builtin,
		Description:  meta.Description,
		Capabilities: meta.Capabilities,
	}, nil
}

func (s *grpcServer) Preflight(ctx context.Context, in *driverv1.JSONPayload) (*driverv1.JSONPayload, error) {
	var cfg pkgdriver.DriverConfig
	if len(in.GetJson()) > 0 {
		if err := json.Unmarshal(in.GetJson(), &cfg); err != nil {
			return nil, fmt.Errorf("decode driver config: %w", err)
		}
	}
	results, err := s.impl.Preflight(ctx, cfg)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(results)
	if err != nil {
		return nil, err
	}
	return &driverv1.JSONPayload{Json: raw}, nil
}

func (s *grpcServer) Provision(req *driverv1.ProvisionRequest, stream driverv1.DriverService_ProvisionServer) error {
	var sess pkgdriver.SessionContext
	if err := json.Unmarshal(req.GetSessionJson(), &sess); err != nil {
		return fmt.Errorf("decode session context: %w", err)
	}
	var cfg pkgdriver.DriverConfig
	if len(req.GetConfigJson()) > 0 {
		if err := json.Unmarshal(req.GetConfigJson(), &cfg); err != nil {
			return fmt.Errorf("decode driver config: %w", err)
		}
	}

	var sendMu sync.Mutex
	sink := func(line string) {
		sendMu.Lock()
		defer sendMu.Unlock()
		_ = stream.Send(&driverv1.ProvisionEvent{
			Event: &driverv1.ProvisionEvent_LogLine{LogLine: line},
		})
	}

	res, err := s.impl.Provision(stream.Context(), sess, cfg, sink)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return err
	}

	sendMu.Lock()
	defer sendMu.Unlock()
	return stream.Send(&driverv1.ProvisionEvent{
		Event: &driverv1.ProvisionEvent_ResultJson{ResultJson: raw},
	})
}

func (s *grpcServer) Status(ctx context.Context, in *driverv1.JSONPayload) (*driverv1.JSONPayload, error) {
	var sess pkgdriver.SessionContext
	if err := json.Unmarshal(in.GetJson(), &sess); err != nil {
		return nil, fmt.Errorf("decode session context: %w", err)
	}
	st, err := s.impl.Status(ctx, sess)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	return &driverv1.JSONPayload{Json: raw}, nil
}

func (s *grpcServer) Targets(ctx context.Context, in *driverv1.JSONPayload) (*driverv1.JSONPayload, error) {
	var sess pkgdriver.SessionContext
	if err := json.Unmarshal(in.GetJson(), &sess); err != nil {
		return nil, fmt.Errorf("decode session context: %w", err)
	}
	targets, err := s.impl.Targets(ctx, sess)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(targets)
	if err != nil {
		return nil, err
	}
	return &driverv1.JSONPayload{Json: raw}, nil
}

func (s *grpcServer) Exec(ctx context.Context, req *driverv1.ExecRequest) (*driverv1.ExecResponse, error) {
	var target pkgdriver.TargetEndpoint
	if err := json.Unmarshal(req.GetTargetJson(), &target); err != nil {
		return nil, fmt.Errorf("decode target endpoint: %w", err)
	}
	var execReq pkgdriver.ExecRequest
	if err := json.Unmarshal(req.GetRequestJson(), &execReq); err != nil {
		return nil, fmt.Errorf("decode exec request: %w", err)
	}
	res, err := s.impl.Exec(ctx, target, execReq)
	if err != nil {
		return nil, err
	}
	return &driverv1.ExecResponse{
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
		ExitCode: int32(res.ExitCode),
	}, nil
}

func (s *grpcServer) OpenPTY(stream driverv1.DriverService_OpenPTYServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	openFrame := first.GetOpen()
	if openFrame == nil {
		return errors.New("expected initial PTYOpen frame")
	}

	var target pkgdriver.TargetEndpoint
	if err := json.Unmarshal(openFrame.GetTargetJson(), &target); err != nil {
		return fmt.Errorf("decode target endpoint: %w", err)
	}
	var opts pkgdriver.PTYOptions
	if len(openFrame.GetOptionsJson()) > 0 {
		if err := json.Unmarshal(openFrame.GetOptionsJson(), &opts); err != nil {
			return fmt.Errorf("decode PTY options: %w", err)
		}
	}

	ptySess, err := s.impl.OpenPTY(stream.Context(), target, opts)
	if err != nil {
		return err
	}
	defer func() { _ = ptySess.Close() }()

	var sendMu sync.Mutex
	sendFrame := func(frame *driverv1.PTYServerFrame) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(frame)
	}

	inDone := make(chan struct{})
	go func() {
		defer close(inDone)
		for {
			frame, recvErr := stream.Recv()
			if recvErr != nil {
				_ = ptySess.Close()
				return
			}
			switch payload := frame.Frame.(type) {
			case *driverv1.PTYClientFrame_Stdin:
				if len(payload.Stdin) > 0 {
					if _, writeErr := ptySess.Write(payload.Stdin); writeErr != nil {
						return
					}
				}
			case *driverv1.PTYClientFrame_Resize:
				if payload.Resize != nil {
					_ = ptySess.Resize(uint16(payload.Resize.Rows), uint16(payload.Resize.Cols))
				}
			case *driverv1.PTYClientFrame_Close:
				if payload.Close {
					_ = ptySess.Close()
					return
				}
			}
		}
	}()

	buf := make([]byte, 4096)
	for {
		n, readErr := ptySess.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if sendErr := sendFrame(&driverv1.PTYServerFrame{
				Frame: &driverv1.PTYServerFrame_Stdout{Stdout: chunk},
			}); sendErr != nil {
				break
			}
		}
		if readErr != nil {
			break
		}
	}

	waitErr := ptySess.Wait()
	if waitErr != nil {
		_ = sendFrame(&driverv1.PTYServerFrame{
			Frame: &driverv1.PTYServerFrame_ExitedError{ExitedError: waitErr.Error()},
		})
	} else {
		_ = sendFrame(&driverv1.PTYServerFrame{
			Frame: &driverv1.PTYServerFrame_Exited{Exited: true},
		})
	}

	_ = ptySess.Close()
	<-inDone
	return nil
}

func (s *grpcServer) FSList(ctx context.Context, req *driverv1.FSPathRequest) (*driverv1.JSONPayload, error) {
	fs, err := s.targetFS(ctx, req.GetTargetJson())
	if err != nil {
		return nil, err
	}
	entries, err := fs.List(ctx, req.GetPath())
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	return &driverv1.JSONPayload{Json: raw}, nil
}

func (s *grpcServer) FSStat(ctx context.Context, req *driverv1.FSPathRequest) (*driverv1.JSONPayload, error) {
	fs, err := s.targetFS(ctx, req.GetTargetJson())
	if err != nil {
		return nil, err
	}
	st, err := fs.Stat(ctx, req.GetPath())
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	return &driverv1.JSONPayload{Json: raw}, nil
}

func (s *grpcServer) FSReadFile(ctx context.Context, req *driverv1.FSPathRequest) (*driverv1.FSReadResponse, error) {
	fs, err := s.targetFS(ctx, req.GetTargetJson())
	if err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(ctx, req.GetPath())
	if err != nil {
		return nil, err
	}
	return &driverv1.FSReadResponse{Data: data}, nil
}

func (s *grpcServer) FSWriteFile(ctx context.Context, req *driverv1.FSWriteRequest) (*driverv1.Empty, error) {
	fs, err := s.targetFS(ctx, req.GetTargetJson())
	if err != nil {
		return nil, err
	}
	if err := fs.WriteFile(ctx, req.GetPath(), req.GetData(), req.GetPerm()); err != nil {
		return nil, err
	}
	return &driverv1.Empty{}, nil
}

func (s *grpcServer) FSMkdirAll(ctx context.Context, req *driverv1.FSPathRequest) (*driverv1.Empty, error) {
	fs, err := s.targetFS(ctx, req.GetTargetJson())
	if err != nil {
		return nil, err
	}
	if err := fs.MkdirAll(ctx, req.GetPath()); err != nil {
		return nil, err
	}
	return &driverv1.Empty{}, nil
}

func (s *grpcServer) FSRemove(ctx context.Context, req *driverv1.FSPathRequest) (*driverv1.Empty, error) {
	mover, err := s.fileMover(ctx, req.GetTargetJson())
	if err != nil {
		return nil, err
	}
	if err := mover.Remove(ctx, req.GetPath()); err != nil {
		return nil, fsStatusError(err)
	}
	return &driverv1.Empty{}, nil
}

func (s *grpcServer) FSRename(ctx context.Context, req *driverv1.FSRenameRequest) (*driverv1.Empty, error) {
	mover, err := s.fileMover(ctx, req.GetTargetJson())
	if err != nil {
		return nil, err
	}
	if err := mover.Rename(ctx, req.GetFrom(), req.GetTo()); err != nil {
		return nil, fsStatusError(err)
	}
	return &driverv1.Empty{}, nil
}

func (s *grpcServer) fileMover(ctx context.Context, rawTarget []byte) (pkgdriver.FileMover, error) {
	fs, err := s.targetFS(ctx, rawTarget)
	if err != nil {
		return nil, err
	}
	mover, ok := fs.(pkgdriver.FileMover)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "this driver cannot delete or rename files")
	}
	return mover, nil
}

// fsStatusError keeps the kind of a file error, so the host can tell a missing file from a clash.
func fsStatusError(err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, os.ErrExist):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, os.ErrPermission):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, pkgdriver.ErrRootPath):
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	return err
}

func (s *grpcServer) Teardown(in *driverv1.JSONPayload, stream driverv1.DriverService_TeardownServer) error {
	var sess pkgdriver.SessionContext
	if err := json.Unmarshal(in.GetJson(), &sess); err != nil {
		return fmt.Errorf("decode session context: %w", err)
	}
	var sendMu sync.Mutex
	sink := func(line string) {
		sendMu.Lock()
		defer sendMu.Unlock()
		_ = stream.Send(&driverv1.LogEvent{Line: line})
	}
	return s.impl.Teardown(stream.Context(), sess, sink)
}

func (s *grpcServer) DiscoverOrphans(ctx context.Context, _ *driverv1.Empty) (*driverv1.JSONPayload, error) {
	orphans, err := s.impl.DiscoverOrphans(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(orphans)
	if err != nil {
		return nil, err
	}
	return &driverv1.JSONPayload{Json: raw}, nil
}

func (s *grpcServer) targetFS(ctx context.Context, rawTarget []byte) (pkgdriver.TargetFS, error) {
	var target pkgdriver.TargetEndpoint
	if err := json.Unmarshal(rawTarget, &target); err != nil {
		return nil, fmt.Errorf("decode target endpoint: %w", err)
	}
	return s.impl.FileSystem(ctx, target)
}
