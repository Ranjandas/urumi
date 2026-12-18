package server

import (
	"errors"
	"io/fs"
	"net/http"
	"strconv"

	"github.com/Ranjandas/urumi/internal/pack"
	"github.com/Ranjandas/urumi/internal/store"
)

// handleSessionPicture serves a picture that the session's questions, hints or Lab Brief show. The app
// fetches it with the token and shows it from a blob: address, so the picture's address never works on its
// own, and only pictures the pack's text names are served.
func (s *Server) handleSessionPicture(w http.ResponseWriter, r *http.Request) {
	rec, err := s.store.GetSession(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	p, err := pack.Load(rec.PackDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "session pack unavailable")
		return
	}
	data, ctype, err := pack.ReadPicture(rec.PackDir, p, r.URL.Query().Get("path"))
	switch {
	case errors.Is(err, pack.ErrPictureNotNamed), errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, "picture not found")
		return
	case err != nil:
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("Cache-Control", "private, no-store")
	// An SVG is a document that can hold scripts. Opened on its own, it must not run any.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
