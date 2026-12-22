package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/config"
	"github.com/Busnes-app/kyyard-server/internal/crypto"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

const (
	SessionCookieName = "ky_session"
	CSRFCookieName    = "ky_csrf"
	HeaderCSRF        = "X-CSRF-Token"
)

var ErrPasswordChangeRequired = errors.New("password change required")

// SignedOut reports whether an AuthenticateRequest error means no valid session: a missing or
// expired session, or (store.ErrForbidden) an installer-managed identity no longer assigned to
// this installation. Any other error is the store failing to answer, which must never be read
// as signed out.
func SignedOut(err error) bool {
	return errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrSessionExpired) || errors.Is(err, store.ErrForbidden)
}

type SessionManager struct {
	store  store.Store
	config config.SecurityConfig
}

func NewSessionManager(st store.Store, cfg config.SecurityConfig) *SessionManager {
	return &SessionManager{
		store:  st,
		config: cfg,
	}
}

// IssueSession creates an active session in the database and writes HttpOnly cookie + CSRF token.
func (sm *SessionManager) IssueSession(ctx context.Context, w http.ResponseWriter, r *http.Request, user *store.User) (*store.Session, string, error) {
	return sm.IssueSSOSession(ctx, w, r, user, "", "", "", time.Now())
}

// IssueSSOSession issues a session for a provider sign-in named by its ID token sid and
// dates it by the ID token's issuedAt, so a back-channel logout for that sid or subject
// ends it. It fails with store.ErrSSOSessionEnded when the provider already ended that
// login. Empty provider and sid issue a local session.
func (sm *SessionManager) IssueSSOSession(ctx context.Context, w http.ResponseWriter, r *http.Request, user *store.User, provider, subject, sid string, issuedAt time.Time) (*store.Session, string, error) {
	rawToken := crypto.RandomHex(32)
	tokenHash := crypto.SHA256Hex([]byte(rawToken))

	ttl := sm.config.SessionTTL
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}

	sess := &store.Session{
		TokenHash:   tokenHash,
		UserID:      user.ID,
		UserAgent:   r.UserAgent(),
		IPAddress:   ClientIP(r, sm.config.TrustedProxies),
		CreatedAt:   issuedAt.UTC(),
		ExpiresAt:   time.Now().UTC().Add(ttl),
		SSOProvider: provider,
		SSOSID:      sid,
		SSOSubject:  subject,
	}

	if err := sm.store.Sessions().CreateSession(ctx, sess, user.PasswordHash); err != nil {
		return nil, "", err
	}

	// Set HttpOnly session cookie
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		Expires:  sess.ExpiresAt,
		HttpOnly: true,
		Secure:   sm.config.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		Domain:   sm.config.CookieDomain,
	})

	sm.setCSRFCookie(w, sess.ExpiresAt)
	return sess, rawToken, nil
}

// setCSRFCookie issues a fresh CSRF token for state-modifying endpoints.
func (sm *SessionManager) setCSRFCookie(w http.ResponseWriter, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    crypto.RandomHex(24),
		Path:     "/",
		Expires:  expires,
		HttpOnly: false, // Read by JS to put into X-CSRF-Token header
		Secure:   sm.config.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		Domain:   sm.config.CookieDomain,
	})
}

// RestoreCSRFCookie issues the CSRF cookie again when the request authenticated with its
// session cookie but carries no CSRF cookie, so a browser that lost it can still send a
// state-changing request (sign-out included) instead of being refused forever. Call it only
// from a same-origin GET that already authenticated sess: the token is unreadable cross-site,
// and every unsafe request still needs the header to match it.
func (sm *SessionManager) RestoreCSRFCookie(w http.ResponseWriter, r *http.Request, sess *store.Session) {
	if r.Method != http.MethodGet || sess == nil {
		return
	}
	if c, err := r.Cookie(CSRFCookieName); err == nil && c.Value != "" {
		return
	}
	c, err := r.Cookie(SessionCookieName)
	if err != nil || c.Value == "" || crypto.SHA256Hex([]byte(c.Value)) != sess.TokenHash {
		return // a Bearer session needs no CSRF cookie
	}
	sm.setCSRFCookie(w, sess.ExpiresAt)
}

// AuthenticateRequest extracts the session token from cookie or Authorization header and returns the user.
func (sm *SessionManager) AuthenticateRequest(r *http.Request) (*store.User, *store.Session, error) {
	var rawToken string

	// 1. Check Bearer token header
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		rawToken = strings.TrimPrefix(authHeader, "Bearer ")
	}

	// 2. Fallback to HttpOnly cookie
	if rawToken == "" {
		if cookie, err := r.Cookie(SessionCookieName); err == nil && cookie.Value != "" {
			rawToken = cookie.Value
		}
	}

	if rawToken == "" {
		return nil, nil, store.ErrNotFound
	}

	tokenHash := crypto.SHA256Hex([]byte(rawToken))
	sess, err := sm.store.Sessions().GetSession(r.Context(), tokenHash)
	if err != nil {
		return nil, nil, err
	}

	user, err := sm.store.Users().GetUserByID(r.Context(), sess.UserID)
	if err != nil {
		return nil, nil, err
	}
	if user.Status != "active" {
		// Still signed out: the account check refuses the session on every request anyway.
		if err := sm.store.Sessions().DeleteSession(r.Context(), tokenHash); err != nil {
			log.Printf("[AUTH] could not delete an inactive account's session: %v", err)
		}
		return nil, nil, store.ErrNotFound
	}
	// An identity no longer assigned to this installation is a definite sign-out; a check the
	// store cannot answer (or an installer record it cannot read) fails closed without being one.
	allowed, err := sm.store.InstallerUserAllowed(r.Context(), user)
	if err != nil {
		return nil, nil, err
	}
	if !allowed {
		return nil, nil, store.ErrForbidden
	}

	// The password transaction may revoke the session between the two reads.
	// Recheck after loading the user so an old session cannot inherit a cleared flag.
	if _, err := sm.store.Sessions().GetSession(r.Context(), tokenHash); err != nil {
		return nil, nil, err
	}

	// A restricted session never authorizes product operations or private settings.
	if user.MustChangePassword && !((r.Method == http.MethodGet && r.URL.Path == "/api/auth/me") || (r.Method == http.MethodPost && (r.URL.Path == "/api/auth/change-password" || r.URL.Path == "/api/auth/logout"))) {
		return nil, nil, ErrPasswordChangeRequired
	}
	return user, sess, nil
}

func ValidateCSRF(r *http.Request) bool {
	cookie, err := r.Cookie(CSRFCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	header := r.Header.Get(HeaderCSRF)
	return len(header) == len(cookie.Value) && subtle.ConstantTimeCompare([]byte(header), []byte(cookie.Value)) == 1
}

// RevokeSession ends every session the request presents (its Bearer token and its session
// cookie, which may belong to different sessions) in one statement, then clears the browser
// cookies. If the delete fails nothing is cleared: a session the store did not delete stays
// valid wherever its token was copied, so the caller reports it and a retry can still end it.
func (sm *SessionManager) RevokeSession(ctx context.Context, w http.ResponseWriter, r *http.Request) error {
	var hashes []string
	if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && bearer != "" {
		hashes = append(hashes, crypto.SHA256Hex([]byte(bearer)))
	}
	if cookie, err := r.Cookie(SessionCookieName); err == nil && cookie.Value != "" {
		hashes = append(hashes, crypto.SHA256Hex([]byte(cookie.Value)))
	}
	if len(hashes) > 0 {
		if err := sm.store.Sessions().DeleteSessions(ctx, hashes...); err != nil {
			return err
		}
	}
	sm.ClearCookies(w)
	return nil
}

// ClearCookies expires the session and CSRF cookies in the browser.
func (sm *SessionManager) ClearCookies(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   sm.config.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		Domain:   sm.config.CookieDomain,
	})

	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		HttpOnly: false,
		Secure:   sm.config.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		Domain:   sm.config.CookieDomain,
	})
}
