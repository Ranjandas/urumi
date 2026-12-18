package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/packmgr"
	"github.com/Ranjandas/urumi/internal/store"
)

// requireTrust lets a session start only if the user has agreed to run packs from its source. If
// not, it answers with the source and what the exam does on the computer, so that the page can ask.
func (s *Server) requireTrust(w http.ResponseWriter, r *http.Request, packDir string, agreed bool, access []pack.HostItem) bool {
	source := s.packMgr.SourceOf(r.Context(), packDir)
	trusted, err := s.store.IsSourceTrusted(r.Context(), source)
	if err == nil && !trusted && agreed {
		trusted, err = true, s.store.TrustSource(r.Context(), source)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if !trusted {
		if access == nil {
			access = []pack.HostItem{}
		}
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":  "This exam can run commands on your computer as you. Confirm that you trust its source to start it.",
			"code":   "trust_required",
			"source": source,
			"access": access,
		})
	}
	return trusted
}

// writePackError answers for a pack that could not be added, updated or removed.
func writePackError(w http.ResponseWriter, err error) {
	var (
		invalid  *packmgr.ValidationError
		version  *packmgr.IncompatibleVersionError
		conflict *packmgr.SourceConflictError
		inUse    *packmgr.InUseError
		changes  *packmgr.ChangesError
		several  *packmgr.SeveralPacksError
	)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "installed pack not found")
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": invalid.Error(), "issues": invalid.Issues})
	case errors.As(err, &version):
		writeError(w, http.StatusUnprocessableEntity, version.Error())
	case errors.As(err, &conflict):
		writeJSON(w, http.StatusConflict, map[string]any{"error": conflict.Error(), "code": "pack_exists"})
	case errors.As(err, &inUse):
		writeError(w, http.StatusConflict, inUse.Error())
	case errors.As(err, &several):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": several.Error(), "code": "several_packs", "source": several.Source,
			"commit": several.Commit, "packs": several.Packs, "incomplete": several.Incomplete,
		})
	case errors.As(err, &changes):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": changes.Error(), "code": "update_changes", "commit": changes.Commit, "files": changes.Files,
		})
	default:
		writeError(w, http.StatusBadRequest, err.Error())
	}
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	switch err := s.store.DeleteSession(r.Context(), id); {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "session not found")
		return
	case errors.Is(err, store.ErrSessionInUse):
		writeError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.mu.Lock()
	delete(s.sessions, id)
	s.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(s.stateDir, id)); err != nil {
		writeError(w, http.StatusInternalServerError, "the attempt is deleted, but not all its files: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}
