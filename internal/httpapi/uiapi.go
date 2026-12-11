package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
)

// registerUIAPI adds the routes the board uses when Google sign-in is on. They
// sit outside the routes table, so they are not part of openapi.json.
func registerUIAPI(mux *http.ServeMux, srv *Server, auth authenticator, log *slog.Logger, m observer) {
	add := func(pattern string, h http.HandlerFunc) {
		// Label by path only, like the routes table; the method is already a
		// separate metric label.
		_, path, _ := strings.Cut(pattern, " ")
		mux.HandleFunc(pattern, instrument(path, log, m, h))
	}
	write := func(h http.HandlerFunc) http.HandlerFunc {
		return sameOriginUI(auth.requireGoogle(h))
	}

	add("GET /ui/login", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/ui", http.StatusFound)
	})
	add("GET /ui/api/whoami", auth.requireGoogle(srv.handleWhoami))
	add("POST /ui/api/gate/freeze", write(srv.handleFreeze))
	add("POST /ui/api/gate/unfreeze", write(srv.handleUnfreeze))
	add("POST /ui/api/schedules", write(srv.handleAddSchedule))
	add("DELETE /ui/api/schedules/{id}", write(srv.handleDeleteSchedule))
}

// sameOriginUI is the CSRF check for board writes: the custom header cannot be
// sent cross-origin without a preflight, and a browser that reports
// Sec-Fetch-Site must report same-origin.
func sameOriginUI(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Kudzu-UI") != "1" {
			writeError(w, http.StatusForbidden, "missing X-Kudzu-UI header")
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			writeError(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		next(w, r)
	}
}

// handleWhoami returns the signed-in Google user's email.
func (s *Server) handleWhoami(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"email": signedInEmail(r.Context())})
}
