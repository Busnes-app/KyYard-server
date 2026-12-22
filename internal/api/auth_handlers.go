package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Busnes-app/ky-primitives/password"
	"github.com/Busnes-app/kyyard-server/internal/auth"
	"github.com/Busnes-app/kyyard-server/internal/crypto"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

type LoginRequest struct {
	Username     string `json:"username"`
	Password     string `json:"password"`
	CaptchaToken string `json:"captcha_token,omitempty"`
}

type MFARequest struct {
	MFAToken string `json:"mfa_token"`
	Code     string `json:"code"`
}

func (s *Server) handlePoWChallenge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	challenge, err := auth.GeneratePoWChallenge(s.config.Captcha.DifficultyPoW, s.config.Security.SessionSecret)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to generate PoW challenge")
		return
	}

	s.writeJSON(w, http.StatusOK, challenge)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if !s.allowAttempt("login:"+s.limitIP(r), 20, time.Minute) {
		s.writeError(w, http.StatusTooManyRequests, "Too many login attempts")
		return
	}

	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		s.writeError(w, http.StatusBadRequest, "Username and password are required")
		return
	}

	// Verify PoW CAPTCHA if enabled
	if s.config.Captcha.Provider == "pow" {
		if req.CaptchaToken == "" || !s.pow.Verify(req.CaptchaToken, s.config.Security.SessionSecret) {
			s.writeError(w, http.StatusForbidden, "Security check failed. Please complete the CAPTCHA puzzle.")
			return
		}
	}
	// Per typed username, existing or not, so a refusal reveals nothing about the account.
	backoffKey := s.loginKey(r, req.Username)
	if !s.beginLogin(backoffKey) {
		s.writeError(w, http.StatusTooManyRequests, "Too many login attempts")
		return
	}

	// Unknown, disabled and wrong-password logins cost one Argon2 verification and answer
	// alike, so neither timing nor status enumerates accounts.
	user, err := s.store.Users().GetUserByUsername(r.Context(), req.Username)
	if errors.Is(err, store.ErrNotFound) {
		password.DummyVerify()
		s.writeError(w, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Authentication error")
		return
	}
	ok, err := password.Verify(req.Password, user.PasswordHash)
	if err != nil || !ok {
		s.writeError(w, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	if user.Status != "active" {
		_ = s.store.Audit().LogAudit(r.Context(), &store.AuditRecord{
			UserID: user.ID, Action: "auth.login", Resource: "session", Result: "denied", Details: "account " + user.Status, IPAddress: s.requestIP(r),
		})
		s.writeError(w, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	s.loginSucceeded(backoffKey)
	s.setLoginDevice(w, r, req.Username)

	// Check if MFA is required
	if user.TOTPEnabled {
		rawChallenge, err := s.beginMFA(r.Context(), user, "", "", "", time.Time{})
		if err != nil {
			s.writeError(w, http.StatusInternalServerError, "Failed to start MFA verification")
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{
			"mfa_required": true,
			"mfa_token":    rawChallenge,
			"methods":      []string{"totp", "recovery_code"},
		})
		return
	}

	// Issue active session
	_, _, err = s.sessions.IssueSession(r.Context(), w, r, user)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to issue session")
		return
	}

	_ = s.store.Audit().LogAudit(r.Context(), &store.AuditRecord{
		UserID:   user.ID,
		Action:   "auth.login",
		Resource: "session",
	})

	s.writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

func (s *Server) handleMFATOTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var req MFARequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	// Key on the client alone. Nothing caller-supplied may reach the key: a token in the key
	// lets one client mint unbounded slots and starve every other window. Same shape as the
	// login limit above, so a client occupies one MFA slot no matter how it spends it.
	if !s.allowAttempt("mfa:"+s.limitIP(r), 20, time.Minute) {
		s.writeError(w, http.StatusTooManyRequests, "Too many MFA attempts")
		return
	}

	challenge, err := s.store.Sessions().ConsumeMFAChallenge(r.Context(), crypto.SHA256Hex([]byte(req.MFAToken)))
	if err != nil {
		s.writeError(w, http.StatusUnauthorized, "Invalid or expired MFA transaction")
		return
	}
	// Per-account, so a botnet spread across many IPs cannot outrun the per-IP window. Each
	// guess already costs a fresh password login, since the challenge is consumed either way.
	if !s.allowAccountAttempt("mfa-user:"+challenge.UserID, 5, 5*time.Minute) {
		s.writeError(w, http.StatusTooManyRequests, "Too many MFA attempts for this account")
		return
	}
	user, err := s.store.Users().GetUserByID(r.Context(), challenge.UserID)
	if err != nil {
		s.writeError(w, http.StatusUnauthorized, "User not found")
		return
	}
	if user.Status != "active" || !user.TOTPEnabled || user.PasswordHash != challenge.PasswordHash {
		s.writeError(w, http.StatusForbidden, "Account is not eligible for MFA login")
		return
	}

	secretBytes, err := crypto.DecryptAESGCM(user.TOTPSecretEnc, s.config.Security.EncryptionKey)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to decrypt MFA secret")
		return
	}

	counter, ok := auth.ValidateTOTP(string(secretBytes), req.Code)
	if !ok {
		s.writeError(w, http.StatusUnauthorized, "Invalid TOTP verification code")
		return
	}
	if err := s.store.Users().SpendTOTPCounter(r.Context(), user.ID, counter); err != nil {
		s.writeError(w, http.StatusUnauthorized, "TOTP code already used")
		return
	}

	if !s.issueMFASession(w, r, user, challenge) {
		return
	}

	_ = s.store.Audit().LogAudit(r.Context(), &store.AuditRecord{
		UserID:   user.ID,
		Action:   "auth.mfa_totp",
		Resource: "session",
	})

	s.writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

func (s *Server) handleMFARecovery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	var req MFARequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	// Key on the client alone. Nothing caller-supplied may reach the key: a token in the key
	// lets one client mint unbounded slots and starve every other window. Same shape as the
	// login limit above, so a client occupies one MFA slot no matter how it spends it.
	if !s.allowAttempt("mfa:"+s.limitIP(r), 20, time.Minute) {
		s.writeError(w, http.StatusTooManyRequests, "Too many MFA attempts")
		return
	}

	challenge, err := s.store.Sessions().ConsumeMFAChallenge(r.Context(), crypto.SHA256Hex([]byte(req.MFAToken)))
	if err != nil {
		s.writeError(w, http.StatusUnauthorized, "Invalid or expired MFA transaction")
		return
	}
	// Per-account, so a botnet spread across many IPs cannot outrun the per-IP window. Each
	// guess already costs a fresh password login, since the challenge is consumed either way.
	if !s.allowAccountAttempt("mfa-user:"+challenge.UserID, 5, 5*time.Minute) {
		s.writeError(w, http.StatusTooManyRequests, "Too many MFA attempts for this account")
		return
	}
	user, err := s.store.Users().GetUserByID(r.Context(), challenge.UserID)
	if err != nil {
		s.writeError(w, http.StatusUnauthorized, "User not found")
		return
	}
	if user.Status != "active" || !user.TOTPEnabled || user.PasswordHash != challenge.PasswordHash {
		s.writeError(w, http.StatusForbidden, "Account is not eligible for MFA login")
		return
	}

	updatedHashes, ok := auth.RedeemRecoveryCode(req.Code, user.RecoveryCodesHash)
	if !ok {
		s.writeError(w, http.StatusUnauthorized, "Invalid or already used recovery code")
		return
	}

	if err := s.store.Users().UpdateRecoveryCodes(r.Context(), user.ID, user.RecoveryCodesHash, updatedHashes); err != nil {
		s.writeError(w, http.StatusUnauthorized, "Recovery code was already used")
		return
	}

	if !s.issueMFASession(w, r, user, challenge) {
		return
	}

	_ = s.store.Audit().LogAudit(r.Context(), &store.AuditRecord{
		UserID:   user.ID,
		Action:   "auth.mfa_recovery_code",
		Resource: "session",
	})

	s.writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if err := s.sessions.RevokeSession(r.Context(), w, r); err != nil {
		s.writeUnavailable(w, err) // still signed in: the cookies stay so a retry can end the session
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"logged_out": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store") // the answer is per session and may set a cookie
	// AuthenticateRequest lets a must-change-password session through on this route (and on
	// change-password and logout), so ErrPasswordChangeRequired never arrives here
	// (TestPasswordChangeRequiredSessionReachesMeSignOutAndChange).
	user, sess, err := s.sessions.AuthenticateRequest(r)
	if err != nil && !auth.SignedOut(err) {
		s.writeUnavailable(w, err)
		return
	}
	if err != nil {
		s.writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
		return
	}
	// A browser that lost its CSRF cookie gets it back here, or it could never sign out.
	s.sessions.RestoreCSRFCookie(w, r, sess)

	s.writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

// beginMFA binds either password or provider verification to the same one-use
// local second-factor transaction. No authenticated session exists yet. A provider
// sign-in passes its provider ID, sid and ID token iat so the session it completes can
// be logged out.
func (s *Server) beginMFA(ctx context.Context, user *store.User, ssoProvider, subject, sid string, issuedAt time.Time) (string, error) {
	raw := crypto.RandomHex(32)
	err := s.store.Sessions().CreateMFAChallenge(ctx, &store.MFAChallenge{
		TokenHash: crypto.SHA256Hex([]byte(raw)), UserID: user.ID, ExpiresAt: time.Now().UTC().Add(5 * time.Minute),
		SSOProvider: ssoProvider, SSOSID: sid, SSOIssuedAt: issuedAt, SSOSubject: subject,
	}, user.PasswordHash)
	return raw, err
}

// issueMFASession issues the session a completed MFA challenge earned, writing the error itself.
func (s *Server) issueMFASession(w http.ResponseWriter, r *http.Request, user *store.User, challenge *store.MFAChallenge) bool {
	issuedAt := time.Now()
	if challenge.SSOProvider != "" {
		issuedAt = challenge.SSOIssuedAt
		ok := s.lockEnabledProvider(r.Context(), challenge.SSOProvider)
		defer s.providersMu.Unlock()
		if !ok {
			s.writeError(w, http.StatusUnauthorized, "Sign-in provider unavailable; sign in again")
			return false
		}
	}
	// The challenge carries the subject the provider proved, so a session is issued only while
	// that same identity is linked: an unlink, and a new link at the provider, between the
	// challenge's consumption and this write gets nothing.
	_, _, err := s.sessions.IssueSSOSession(r.Context(), w, r, user, challenge.SSOProvider, challenge.SSOSubject, challenge.SSOSID, issuedAt)
	if errors.Is(err, store.ErrSSOSessionEnded) {
		s.writeError(w, http.StatusUnauthorized, "Sign-in already ended at the provider; sign in again")
		return false
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to issue session")
		return false
	}
	return true
}
