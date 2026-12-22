package store_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

// A write whose row count cannot be read is an outage, not a refusal: the call returns that
// error instead of "not found", "forbidden" or "stale event". Where the write runs in a
// transaction it is rolled back, so the same call then succeeds. Not parallel: the failing read
// is process-wide.
func TestAnUnreadRowCountIsNotARefusal(t *testing.T) {
	ctx := context.Background()
	unread := errors.New("injected row count failure")
	const idle = 91 * 24 * time.Hour
	for _, tc := range []struct {
		name string
		// autocommit: a single statement outside a transaction, already applied when the count
		// is read, so the repeat is a refusal by design.
		autocommit bool
		prepare    func(*testing.T, store.Store, store.TenantAccess) func() error
	}{
		{"revoke agent token", false, func(t *testing.T, st store.Store, a store.TenantAccess) func() error {
			tok := mustAgentToken(t, st, a, store.ScopeMCPRead)
			return func() error { return st.Tenancy().RevokeAgentToken(ctx, a, tok.ID) }
		}},
		{"expire idle agent token", false, func(t *testing.T, st store.Store, a store.TenantAccess) func() error {
			tok := mustAgentToken(t, st, a, store.ScopeMCPRead)
			return func() error {
				gone, err := st.Tenancy().ExpireIdleAgentTokens(ctx, time.Now().Add(idle), "")
				rows := auditRows(t, st, "agent_token.expired")
				if err != nil {
					if list, lerr := st.Tenancy().ListAgentTokens(ctx, a); lerr != nil || len(list) != 1 || len(rows) != 0 {
						t.Fatalf("a failed expiry changed something: %+v %v, audit %+v", list, lerr, rows)
					}
					return err
				}
				if len(gone) != 1 || gone[0].ID != tok.ID || len(rows) != 1 {
					t.Fatalf("expiry: %+v, audit %+v", gone, rows)
				}
				return nil
			}
		}},
		{"revoke status feed", false, func(t *testing.T, st store.Store, a store.TenantAccess) func() error {
			feed, err := st.Tenancy().CreateStatusFeed(ctx, a, "pager")
			mustTenant(t, err)
			return func() error { return st.Tenancy().RevokeStatusFeed(ctx, a, feed.ID) }
		}},
		{"revoke service token", false, func(t *testing.T, st store.Store, a store.TenantAccess) func() error {
			issue := mustClaim(t, st, mustPairing(t, st, a).Code, "kypulse", "10.0.0.2")
			tok, err := st.Tenancy().LookupServiceToken(ctx, issue.Token)
			mustTenant(t, err)
			return func() error { return st.Tenancy().RevokeServiceToken(ctx, a, tok.ID) }
		}},
		{"claim service token", false, func(t *testing.T, st store.Store, a store.TenantAccess) func() error {
			p := mustPairing(t, st, a)
			return func() error {
				_, err := st.Tenancy().ClaimServiceToken(ctx, p.Code, "kypulse", "10.0.0.2")
				return err
			}
		}},
		{"enroll endpoint", false, func(t *testing.T, st store.Store, a store.TenantAccess) func() error {
			req := enrollment(t, st, a)
			return func() error { _, err := st.Tenancy().Enroll(ctx, req); return err }
		}},
		{"claim endpoint session", false, func(t *testing.T, st store.Store, a store.TenantAccess) func() error {
			e, err := st.Tenancy().Enroll(ctx, enrollment(t, st, a))
			mustTenant(t, err)
			return func() error { return st.Tenancy().ClaimEndpointSession(ctx, e.ID, "session") }
		}},
		{"unlink sign-in", false, func(t *testing.T, st store.Store, _ store.TenantAccess) func() error {
			mustTenant(t, st.Users().CreateUser(ctx, &store.User{ID: "local", Username: "local", PasswordHash: "hash", Role: "user", Status: "active", SSOProvider: "local"}))
			mustTenant(t, st.Sessions().CreateSession(ctx, &store.Session{TokenHash: "session", UserID: "local", CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Hour)}, "hash"))
			mustTenant(t, st.Users().LinkSSO(ctx, "local", "session", "hash", "idp_test", "subject", "127.0.0.1"))
			return func() error { return st.Users().UnlinkSSO(ctx, "local", "hash", "idp_test", "127.0.0.1") }
		}},
		{"update user", false, func(t *testing.T, st store.Store, _ store.TenantAccess) func() error {
			tenantUser(t, st, "someone", "user", "local", "active")
			u, err := st.Users().GetUserByID(ctx, "someone")
			mustTenant(t, err)
			return func() error { return st.Users().UpdateUser(ctx, u) }
		}},
		{"delete user", false, func(t *testing.T, st store.Store, _ store.TenantAccess) func() error {
			tenantUser(t, st, "someone", "user", "local", "active")
			return func() error { return st.Users().DeleteUser(ctx, "someone") }
		}},
		{"directory event", false, func(t *testing.T, st store.Store, _ store.TenantAccess) func() error {
			ev := store.DirectoryEvent{Provider: "kysignon", ID: "event-1", Subject: "subject", At: time.Now()}
			return func() error {
				return st.Users().ApplyDirectoryEvent(ctx, ev, func(store.DirectoryTx) error { return nil })
			}
		}},
		{"update suite operation", true, func(t *testing.T, st store.Store, _ store.TenantAccess) func() error {
			op := &store.SuiteOperation{ID: "5a1e5b8e-4b7a-4c55-9a37-2f1c4f0e8b11", ActorID: "usr_a", Kind: "upgrade", Apps: []string{}, State: "running", StartedAt: time.Now().UTC()}
			mustTenant(t, st.Suite().CreateSuiteOperation(ctx, op))
			op.State = "failed"
			return func() error { return st.Suite().UpdateSuiteOperation(ctx, op) }
		}},
		{"consume device pairing", true, func(t *testing.T, st store.Store, _ store.TenantAccess) func() error {
			mustTenant(t, st.Devices().CreatePairing(ctx, &store.DevicePairing{Secret: "pair", Status: "pending", ExpiresAt: time.Now().UTC().Add(time.Minute)}))
			return func() error { return st.Devices().ConsumePairing(ctx, "pair", "phone", "ios", "") }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, a := orgAdmin(t)
			call := tc.prepare(t, st, a)
			restore := store.FailRowCountsForTest(unread)
			defer restore() // also when call fails the test
			err := call()
			restore()
			if !errors.Is(err, unread) {
				t.Fatalf("an unread count answered %v", err)
			}
			for _, refusal := range []error{store.ErrNotFound, store.ErrForbidden, store.ErrStaleEvent, store.ErrInstallerOwned} {
				if errors.Is(err, refusal) {
					t.Fatalf("an unread count also reads as %v", refusal)
				}
			}
			switch err := call(); {
			case tc.autocommit && !errors.Is(err, store.ErrNotFound):
				t.Fatalf("repeat of an applied write: %v", err)
			case !tc.autocommit && err != nil:
				t.Fatalf("the failed call was not rolled back: %v", err)
			}
		})
	}
}

// enrollment mints a token in a new environment of a's organization and proves a new key for it.
func enrollment(t *testing.T, st store.Store, a store.TenantAccess) store.EnrollmentRequest {
	t.Helper()
	ctx := context.Background()
	mustTenant(t, st.Tenancy().CreateEnvironment(ctx, &store.Environment{ID: "env", OrganizationID: a.OrganizationID, Name: "Prod"}))
	a.EnvironmentID = "env"
	tok, err := st.Tenancy().CreateEnrollmentToken(ctx, a, "docker", "")
	mustTenant(t, err)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	mustTenant(t, err)
	return store.EnrollmentRequest{Token: tok.Secret, PublicKey: pub, Proof: ed25519.Sign(priv, protocol.Preimage(protocol.ContextEnroll, tok.Secret)), Name: "host"}
}
