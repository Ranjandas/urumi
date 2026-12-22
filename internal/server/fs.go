package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/Ranjandas/urumi/pkg/driver"
)

// maxEditorFile is the largest file that the editor opens and saves.
const maxEditorFile = 5 << 20

func writeFileTooLarge(w http.ResponseWriter) {
	writeError(w, http.StatusRequestEntityTooLarge, "The file is too large for the editor (the limit is 5 MB). Use the terminal instead.")
}

func (s *Server) openTargetFS(w http.ResponseWriter, r *http.Request) (driver.TargetFS, bool) {
	sessionID := r.PathValue("id")
	targetID := r.PathValue("target")

	drv, target, err := s.resolveSessionTarget(r.Context(), sessionID, targetID, labFileStates)
	if err != nil {
		writeTargetResolveError(w, err)
		return nil, false
	}
	tfs, err := drv.FileSystem(r.Context(), target)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("target filesystem unavailable: %v", err))
		return nil, false
	}
	return tfs, true
}

func (s *Server) handleFSList(w http.ResponseWriter, r *http.Request) {
	tfs, ok := s.openTargetFS(w, r)
	if !ok {
		return
	}
	reqPath := r.URL.Query().Get("path")
	if reqPath == "" {
		reqPath = "."
	}
	entries, err := tfs.List(r.Context(), reqPath)
	if err != nil {
		writeFSError(w, err)
		return
	}
	if entries == nil {
		entries = []driver.FileEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    reqPath,
		"entries": entries,
	})
}

func (s *Server) handleFSRead(w http.ResponseWriter, r *http.Request) {
	tfs, ok := s.openTargetFS(w, r)
	if !ok {
		return
	}
	reqPath := r.URL.Query().Get("path")
	if reqPath == "" {
		writeError(w, http.StatusBadRequest, "path query parameter is required")
		return
	}
	raw := r.URL.Query().Get("raw") == "1"
	if !raw {
		info, err := tfs.Stat(r.Context(), reqPath)
		if err != nil {
			writeFSError(w, err)
			return
		}
		if info.Size > maxEditorFile {
			writeFileTooLarge(w)
			return
		}
	}
	data, err := tfs.ReadFile(r.Context(), reqPath)
	if err != nil {
		writeFSError(w, err)
		return
	}
	if raw {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	version := fileVersion(data)
	if r.URL.Query().Get("known") == version {
		writeJSON(w, http.StatusOK, map[string]any{"path": reqPath, "size": len(data), "version": version, "unchanged": true})
		return
	}
	// JSON text cannot carry other encodings without damage, so the editor must not save such files.
	binary := !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    reqPath,
		"content": strings.ToValidUTF8(string(data), "\uFFFD"),
		"size":    len(data),
		"binary":  binary,
		"version": version,
	})
}

// fileVersion identifies a file's content. Times are not precise enough: a command can change a file twice in a second.
func fileVersion(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// changedSince reports whether the file no longer has the content that version stands for, also when it is gone.
func changedSince(ctx context.Context, tfs driver.TargetFS, path, version string) (bool, error) {
	info, err := tfs.Stat(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if info.Size > maxEditorFile {
		return true, nil
	}
	data, err := tfs.ReadFile(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return err == nil && fileVersion(data) != version, err
}

type fsWriteRequest struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Perm       uint32 `json:"perm,omitempty"`
	CreateOnly bool   `json:"createOnly,omitempty"`
	// IfVersion is the version the editor read. The file is only written if it still has that content.
	IfVersion string `json:"ifVersion,omitempty"`
}

func (s *Server) handleFSWrite(w http.ResponseWriter, r *http.Request) {
	tfs, ok := s.openTargetFS(w, r)
	if !ok {
		return
	}
	var req fsWriteRequest
	// JSON escapes can make the body several times larger than the file.
	if err := decodeJSONBodyLimit(r, &req, 6*maxEditorFile+1<<20); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	if len(req.Content) > maxEditorFile {
		writeFileTooLarge(w)
		return
	}
	if req.IfVersion != "" {
		changed, err := changedSince(r.Context(), tfs, req.Path, req.IfVersion)
		if err != nil {
			writeFSError(w, err)
			return
		}
		if changed {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": "The file changed since it was opened, so it was not saved.", "code": "file_changed",
			})
			return
		}
	}
	perm := req.Perm
	if perm == 0 {
		perm = 0o644
	}
	var writeErr error
	if req.CreateOnly {
		if ew, ok := tfs.(driver.ExclusiveWriter); ok {
			writeErr = ew.WriteFileExclusive(r.Context(), req.Path, []byte(req.Content), perm)
		} else {
			if _, statErr := tfs.Stat(r.Context(), req.Path); statErr == nil {
				writeErr = fmt.Errorf("file %q already exists: %w", req.Path, os.ErrExist)
			} else if isPathTraversalError(statErr) || errors.Is(statErr, os.ErrPermission) {
				writeErr = statErr
			} else {
				writeErr = tfs.WriteFile(r.Context(), req.Path, []byte(req.Content), perm)
			}
		}
	} else {
		writeErr = tfs.WriteFile(r.Context(), req.Path, []byte(req.Content), perm)
	}
	if writeErr != nil {
		writeFSError(w, writeErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    req.Path,
		"size":    len(req.Content),
		"version": fileVersion([]byte(req.Content)),
	})
}

type fsMkdirRequest struct {
	Path string `json:"path"`
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	tfs, ok := s.openTargetFS(w, r)
	if !ok {
		return
	}
	var req fsMkdirRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	if err := tfs.MkdirAll(r.Context(), req.Path); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    req.Path,
		"created": true,
	})
}

type fsDeleteRequest struct {
	Path string `json:"path"`
}

func (s *Server) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	tfs, ok := s.openTargetFS(w, r)
	if !ok {
		return
	}
	var req fsDeleteRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	mover, ok := tfs.(driver.FileMover)
	if !ok {
		writeError(w, http.StatusNotImplemented, "This target cannot delete files from the editor. Use the terminal instead.")
		return
	}
	if err := mover.Remove(r.Context(), req.Path); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    req.Path,
		"deleted": true,
	})
}

type fsRenameRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (s *Server) handleFSRename(w http.ResponseWriter, r *http.Request) {
	tfs, ok := s.openTargetFS(w, r)
	if !ok {
		return
	}
	var req fsRenameRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.From) == "" || strings.TrimSpace(req.To) == "" {
		writeError(w, http.StatusBadRequest, "from and to are required")
		return
	}
	mover, ok := tfs.(driver.FileMover)
	if !ok {
		writeError(w, http.StatusNotImplemented, "This target cannot rename files from the editor. Use the terminal instead.")
		return
	}
	if err := mover.Rename(r.Context(), req.From, req.To); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"from": req.From,
		"to":   req.To,
	})
}

func isPathTraversalError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "escapes root") ||
		strings.Contains(msg, "outside root") ||
		strings.Contains(msg, "path traversal") ||
		strings.Contains(msg, "invalid path")
}

func writeFSError(w http.ResponseWriter, err error) {
	if writeHostKeyError(w, err) {
		return
	}
	switch {
	case isPathTraversalError(err):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, driver.ErrRootPath):
		writeError(w, http.StatusBadRequest, "The top folder cannot be deleted or renamed.")
	case errors.Is(err, os.ErrExist):
		writeError(w, http.StatusConflict, "File already exists")
	case errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, os.ErrPermission):
		writeError(w, http.StatusForbidden, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
