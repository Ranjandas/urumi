package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/packmgr"
	"github.com/Ranjandas/urumi/internal/sandbox"
	"github.com/Ranjandas/urumi/internal/store"
)

// requireTrust lets a session start only if the person trusts the pack's source and agreed to what the
// profile asks for beyond the sandbox's defaults. If not, it answers with the source and the review of
// what the scenario does on the computer, so that the page can ask. A scenario that turns the sandbox off also
// needs allowUnsandboxed, which the page sends after asking a second time.
func (s *Server) requireTrust(w http.ResponseWriter, r *http.Request, req createSessionRequest, packDir, packID, profile string, review pack.HostReview, asked pack.Grant) bool {
	if !sandbox.Enabled() || review.Why == pack.WhyContainers {
		// Nothing to grant to the sandbox: it isn't running commands, or nothing runs on the computer.
		// Tools are still downloaded, so a new or changed one is still asked about.
		asked = pack.Grant{Tools: asked.Tools}
	}
	c, err := s.packMgr.CheckConsent(r.Context(), packDir, packID, profile, asked)
	if err == nil && c.Needed() && req.TrustSource && (!c.NeedsUnsandboxed() || req.AllowUnsandboxed) {
		if err = s.packMgr.Agree(r.Context(), c, packID, profile); err == nil {
			return true
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if !c.Needed() {
		return true
	}
	msg := "This scenario can run commands on your computer. Confirm that you trust the pack it comes from to start it."
	if c.Trusted {
		msg = "This scenario now asks for more than you agreed to. Confirm to start it."
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":       msg,
		"code":        "trust_required",
		"source":      c.Source,
		"trusted":     c.Trusted,
		"unsandboxed": c.NeedsUnsandboxed(),
		"review":      review,
		"access":      review.Items,
	})
	return false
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
