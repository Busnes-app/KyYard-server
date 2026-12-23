package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/Busnes-app/ky-primitives/applysetup"
	"github.com/Busnes-app/ky-primitives/syncauth"
	"github.com/Busnes-app/kyyard-server/internal/auth"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

// directoryUnavailable answers a directory delivery this server cannot take now, for a reason of
// its own: 503, so KyIdentity sends the same one again. why is logged: fixed text, since the cause
// may name the person.
func (s *Server) directoryUnavailable(w http.ResponseWriter, why string) {
	log.Printf("installer directory delivery not applied: %s", why)
	w.Header().Set("Retry-After", "5")
	s.writeError(w, http.StatusServiceUnavailable, "Directory temporarily unavailable")
}

func (s *Server) handleInstallerDirectory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, 405, "Method not allowed")
		return
	}
	b, managed, err := s.store.InstallerConfiguration(r.Context())
	if err != nil {
		s.directoryUnavailable(w, "setup unreadable")
		return
	}
	if !managed {
		s.directoryUnavailable(w, "setup missing")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, (64<<10)+1))
	if err != nil || len(raw) > 64<<10 {
		s.writeError(w, 400, "Invalid directory body")
		return
	}
	secret, err := applysetup.Secret(b.SSO.DirectorySecretFile)
	if err != nil || len(secret) < syncauth.MinKeyBytes {
		s.directoryUnavailable(w, "credential unavailable")
		return
	}
	event, err := syncauth.Verify([]byte(secret), syncauth.FromRequest(r), raw, syncauth.Options{})
	if err != nil {
		s.writeError(w, 401, "Invalid directory signature")
		return
	}
	var resource struct {
		ID     string `json:"id"`
		Active *bool  `json:"active"`
		Meta   struct {
			Version string `json:"version"`
		} `json:"meta"`
		Roles []struct {
			Value string `json:"value"`
		} `json:"roles"`
	}
	if json.Unmarshal(raw, &resource) != nil || !applysetup.Identifier(resource.ID) || len(resource.ID) > 255 {
		s.writeError(w, 400, "Invalid directory identity")
		return
	}
	revision := strings.TrimSuffix(strings.TrimPrefix(resource.Meta.Version, `W/"`), `"`)
	if resource.Meta.Version != `W/"`+revision+`"` || ((event.Type == "user.created" || event.Type == "user.updated") && resource.Active == nil) {
		s.writeError(w, 400, "Invalid directory revision or assignment")
		return
	}
	admin := false
	for _, role := range resource.Roles {
		if role.Value == "kyyard.admin" {
			admin = true
		}
	}
	active := resource.Active != nil && *resource.Active
	sum := sha256.Sum256(append([]byte(event.Type+"\x00"), raw...))
	if err = s.store.ApplyInstallerDirectory(r.Context(), b.SSO.IssuerURL, resource.ID, event.Type, revision, hex.EncodeToString(sum[:]), active, admin); err != nil {
		switch {
		case errors.Is(err, store.ErrDirectoryRefused):
			s.writeError(w, 422, "Directory revision or assigned identity refused")
		case errors.Is(err, store.ErrDirectoryState):
			s.directoryUnavailable(w, "retained state unreadable")
		default:
			s.directoryUnavailable(w, "store failed")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleInstallerNetwork(w http.ResponseWriter, r *http.Request) {
	trusted := auth.TrustedPeer(r, s.config.Security.TrustedProxies)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if trusted {
		switch r.Header.Get("X-Forwarded-Proto") {
		case "https", "http":
			scheme = r.Header.Get("X-Forwarded-Proto")
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, 200, map[string]any{"clientIp": auth.ClientIP(r, s.config.Security.TrustedProxies), "proxyHeadersTrusted": trusted, "scheme": scheme})
}
