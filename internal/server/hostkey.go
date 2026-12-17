package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Ranjandas/urumi/pkg/driver"
)

// writeHostKeyError answers if err reports a changed SSH host key, so that the page can offer to
// trust the new one.
func writeHostKeyError(w http.ResponseWriter, err error) bool {
	var changed *driver.HostKeyChangedError
	if !errors.As(err, &changed) {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]string{
		"error":       changed.Error(),
		"code":        "host_key_changed",
		"fingerprint": changed.Got,
	})
	return true
}

// handleTrustHostKey accepts a target's new SSH host key. The request names the key that the user
// saw, so a third key that appears meanwhile is not trusted.
func (s *Server) handleTrustHostKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !strings.HasPrefix(req.Fingerprint, "SHA256:") {
		writeError(w, http.StatusBadRequest, "fingerprint is required")
		return
	}
	drv, target, err := s.resolveSessionTarget(r.Context(), r.PathValue("id"), r.PathValue("target"), labFileStates)
	if err != nil {
		writeTargetResolveError(w, err)
		return
	}
	truster, ok := drv.(driver.HostKeyTruster)
	if !ok || target.Transport.Type != "ssh" {
		writeError(w, http.StatusBadRequest, "this target does not use SSH host keys")
		return
	}
	if err := truster.TrustHostKey(target, req.Fingerprint); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"trusted": true})
}
