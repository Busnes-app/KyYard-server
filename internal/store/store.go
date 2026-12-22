package store

import (
	"context"
	"errors"
	"github.com/Busnes-app/ky-primitives/applysetup"
	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/permissions"
	"time"
)

var (
	ErrRevisionCorrupt  = errors.New("application revision digest mismatch")
	ErrRevisionConflict = errors.New("application revision changed")
	ErrApplicationLimit = errors.New("application storage limit reached")
	ErrForbidden        = errors.New("tenant access denied")
	ErrInvalid          = errors.New("invalid tenant input")
	ErrNotFound         = errors.New("record not found")
	ErrAlreadyExists    = errors.New("record already exists")
	ErrLastAdmin        = errors.New("organization needs one active administrator")
	ErrStaleEvent       = errors.New("directory event already applied or older than the last one")
	// ErrEndpointOffline says the endpoint is not connected, so there is nowhere to send a
	// command. It is distinct from a bad request: the caller asked for something reasonable
	// that cannot happen right now.
	ErrEndpointOffline = errors.New("endpoint is not connected")
	ErrInUse           = errors.New("record is still referenced")
	ErrRotationPending = errors.New("a rotated key is already awaiting review")
	ErrRotationBlocked = errors.New("rotation is blocked until a duplicate connection is cleared")
	ErrSessionExpired  = errors.New("session expired")
	ErrPairingExpired  = errors.New("pairing session expired")
	// ErrSSOSessionEnded means the identity provider already ended the login being signed in.
	ErrSSOSessionEnded   = errors.New("SSO session already ended")
	ErrDeploymentPlanned = errors.New("a live deployment plan exists")
	// ErrDeploymentInProgress says a deployment is applying: neither a new plan nor a
	// release may proceed until it settles.
	ErrDeploymentInProgress = errors.New("a deployment is being applied")
	// ErrRemovalTooLarge says an instance holds more containers than one removal frame names.
	ErrRemovalTooLarge = errors.New("instance has more containers than one removal takes")
	// ErrRegistryNotConfigured says an image's host has no registry entry and the
	// organization has not opted in to anonymous pulls.
	ErrRegistryNotConfigured = errors.New("registry not configured")
	// ErrPrivateRegistriesDisabled refuses allow_private while the operator has not set
	// KY_REGISTRY_ALLOW_PRIVATE.
	ErrPrivateRegistriesDisabled = errors.New("private registries are disabled by the operator")
	ErrMappingRequired           = errors.New("application has no adopted mapping")
	// ErrRuntimeUnsupported is an action the endpoint's runtime cannot take: a Docker action on
	// a Kubernetes endpoint, a pod log on a Docker one.
	ErrRuntimeUnsupported = errors.New("the endpoint's runtime does not support this action")
	// ErrUnreadableResult is a deployment result that fails validation even read as an older
	// agent's: nothing is stored, and the row waits for another answer or the sweep.
	ErrUnreadableResult = errors.New("unreadable deployment result")
	// ErrNamespaceUnknown is a mapping to a namespace the cluster's manifest does not list.
	ErrNamespaceUnknown = errors.New("the namespace is not one the cluster's manifest grants")
	// ErrPairingCodesExhausted says every draw within the retry budget collided with another
	// organization's still-live code; the caller may simply try again.
	ErrPairingCodesExhausted = errors.New("could not mint a unique pairing code")
)

// Store defines the unified storage contract implemented across SQLite, PostgreSQL, and MySQL.
type Store interface {
	InstallerConfiguration(context.Context) (applysetup.Common, bool, error)
	ApplyInstaller(context.Context, applysetup.Common, bool) (applysetup.Report, error)
	InstallerUserAllowed(context.Context, *User) (bool, error)
	ApplyInstallerDirectory(context.Context, string, string, string, string, string, bool, bool) error
	RevokeInstallerIdentity(context.Context, string, string) error
	Tenancy() TenancyStore
	Users() UserStore
	Sessions() SessionStore
	Devices() DeviceStore
	Audit() AuditStore
	Settings() SettingsStore
	Suite() SuiteStore

	Driver() string
	// SampleCeiling is the stored metric rows allowed per endpoint.
	SampleCeiling() int
	Ping(ctx context.Context) error
	Close() error
	// SetAllowPrivileged is KY_CONTAINER_ALLOW_PRIVILEGED for the application deploy path, set
	// at startup: off, a deploy never carries a host-level bind onto another image.
	SetAllowPrivileged(bool)

	// Usage reports the bytes the database occupies and Budget the ceiling it is measured
	// against, zero when the check is disabled. Pressure says what that means for telemetry;
	// audit is never refused, whatever the pressure.
	Usage(ctx context.Context) (int64, error)
	Budget() int64
	EvaluatePressure(ctx context.Context) (Pressure, error)
	Pressure() Pressure
}

// Pressure is how close stored data is to its disk budget (docs/retention-policy.md).
type Pressure int32

const (
	// PressureNormal accepts everything.
	PressureNormal Pressure = iota
	// PressureDegraded refuses metrics: they are the cheapest telemetry to lose and the
	// fastest to grow. Inventory, heartbeats, endpoint state and audit continue.
	PressureDegraded
	// PressureStopped refuses inventory as well. Heartbeats, endpoint state and audit
	// continue, so the fleet stays visible and every refusal is still recorded.
	PressureStopped
)

func (p Pressure) String() string {
	switch p {
	case PressureDegraded:
		return "degraded"
	case PressureStopped:
		return "stopped"
	default:
		return "normal"
	}
}

// UserStore defines repository operations for accounts.
type UserStore interface {
	CreateUser(ctx context.Context, u *User) error
	GetUserByID(ctx context.Context, id string) (*User, error)
	GetUserByUsername(ctx context.Context, username string) (*User, error)
	GetUserByEmail(ctx context.Context, email string) (*User, error)
	GetUserBySSO(ctx context.Context, provider, subject string) (*User, error)
	LinkSSO(ctx context.Context, userID, sessionHash, passwordHash, provider, subject, ip string) error
	ListSSOIdentities(ctx context.Context, userID string) ([]SSOIdentity, error)
	// UnlinkSSO removes a local account's identity at provider under the proven password hash.
	UnlinkSSO(ctx context.Context, userID, passwordHash, provider, ip string) error
	// UpdateUser writes every column from u, credentials included: a trusted full-row write for
	// fixtures. The identity provider writes through ApplyDirectoryEvent instead.
	UpdateUser(ctx context.Context, u *User) error
	ResetAdminPassword(ctx context.Context, userID, newHash string) error
	CompletePasswordChange(ctx context.Context, userID, oldHash, newHash, ip string) error
	// ChangePassword is CompletePasswordChange for an unflagged account: same revocation and audit.
	ChangePassword(ctx context.Context, userID, oldHash, newHash, ip string) error
	UpdateRecoveryCodes(ctx context.Context, userID, oldHashes, newHashes string) error
	// UpdateMFA compares and swaps the MFA state under the password hash and audits action.
	UpdateMFA(ctx context.Context, userID, passwordHash string, from, to MFAState, action, ip string) error
	// SpendTOTPCounter records counter as used. It returns ErrAlreadyExists when counter is
	// not greater than the stored one, which is how a replayed code inside the skew window fails.
	SpendTOTPCounter(ctx context.Context, userID string, counter int64) error
	// DeleteUser is a local deletion: it refuses with ErrLastAdmin to leave an organization the
	// user administers without an active administrator, the guard membership writes keep.
	DeleteUser(ctx context.Context, id string) error
	// ApplyDirectoryEvent claims ev and runs apply in one transaction: the replay marker, the
	// subject's watermark and apply's writes commit together or not at all, so a failed or
	// cancelled event leaves nothing behind and the provider's retry applies. It returns
	// ErrStaleEvent for an event ID already applied, or one older than the last applied event
	// for the same subject. Events are only acceptable within DirectoryEventWindow of now.
	// apply must not use the Store itself: it would wait on this transaction.
	ApplyDirectoryEvent(ctx context.Context, ev DirectoryEvent, apply func(DirectoryTx) error) error
	ListUsers(ctx context.Context, offset, limit int) ([]*User, int, error)
	CountUsers(ctx context.Context) (int, error)
}

// DirectoryEvent identifies one signed identity provider event.
type DirectoryEvent struct {
	Provider, ID, Subject string
	At                    time.Time
}

// DirectoryTx is the identity provider's reads and writes inside one event's transaction.
// Its writes always apply; an organization they leave without an active administrator gets
// an organization.last_admin_lost audit row.
type DirectoryTx interface {
	GetUserBySSO(provider, subject string) (*User, error)
	GetUserByUsername(username string) (*User, error)
	CreateUser(u *User) error
	// UpdateUserIdentity writes only username, email, display name, role and status, leaving
	// credential and MFA columns to their own compare-and-swap writers.
	UpdateUserIdentity(u *User) error
	DeleteUser(id string) error
	DeleteUserSessions(userID string) error
}

// SessionStore defines repository operations for active login sessions.
type SessionStore interface {
	CreateSession(ctx context.Context, s *Session, expectedPasswordHash string) error
	GetSession(ctx context.Context, tokenHash string) (*Session, error)
	DeleteSession(ctx context.Context, tokenHash string) error
	// DeleteSessions ends every listed session in one statement: all of them or none.
	DeleteSessions(ctx context.Context, tokenHashes ...string) error
	DeleteUserSessions(ctx context.Context, userID string) error
	CleanExpiredSessions(ctx context.Context) error
	// EndSSOSession ends every session of a provider login and fences its sid until fenceUntil.
	EndSSOSession(ctx context.Context, provider, sid string, fenceUntil time.Time) error
	// EndSSOSubject ends the provider subject's sessions from that provider created before
	// cutoff and fences that subject's earlier logins until fenceUntil.
	EndSSOSubject(ctx context.Context, provider, subject string, cutoff, fenceUntil time.Time) error
	// EndSSOProvider ends every session and pending MFA challenge a provider's sign-ins made:
	// the provider was removed or disabled, and can no longer log them out itself.
	EndSSOProvider(ctx context.Context, provider string) error
	CreateMFAChallenge(ctx context.Context, challenge *MFAChallenge, expectedPasswordHash string) error
	ConsumeMFAChallenge(ctx context.Context, tokenHash string) (*MFAChallenge, error)
}

// DeviceStore handles 90s ephemeral QR pairing sessions and paired push clients.
type DeviceStore interface {
	CreatePairing(ctx context.Context, p *DevicePairing) error
	GetPairingBySecret(ctx context.Context, secret string) (*DevicePairing, error)
	ConsumePairing(ctx context.Context, secret, deviceName, platform, pushToken string) error
	CleanExpiredPairings(ctx context.Context) error
}

// AuditStore logs security events.
type AuditStore interface {
	LogAudit(ctx context.Context, r *AuditRecord) error
	ListAuditRecords(ctx context.Context, offset, limit int) ([]*AuditRecord, int, error)
}

// SettingsStore handles persistent key-value configuration.
type SettingsStore interface {
	GetSetting(ctx context.Context, key string) (string, error)
	SetSetting(ctx context.Context, key, val string) error
	DeleteSetting(ctx context.Context, key string) error
	GetAllSettings(ctx context.Context) (map[string]string, error)
}

// TenancyStore provides authorized operations through TenantAccess. The raw methods
// below Initialize are trusted persistence helpers for bootstrap and management.
type TenancyStore interface {
	ReadInspectionTarget(context.Context, TenantAccess, string, string) (protocol.InspectionTarget, error)
	// ContainerManaged (endpoint.read) reports whether an adopted application instance owns the container.
	ContainerManaged(ctx context.Context, access TenantAccess, endpointID, containerID string) (bool, error)
	// RecordConfigurationRead writes the container.configuration.read row under container.configure.
	RecordConfigurationRead(ctx context.Context, access TenantAccess, endpointID string, target protocol.InspectionTarget, unsupported int) error
	PreviewApplicationAdoption(context.Context, TenantAccess, string, string, string) (*AdoptionPreview, error)
	AdoptApplication(context.Context, TenantAccess, string, AdoptionRequest) (*ApplicationInstance, error)
	ReleaseApplication(context.Context, TenantAccess, string, string, string) error
	ListApplicationInstances(context.Context, TenantAccess, string) ([]ApplicationInstance, error)
	ReadApplicationInstance(ctx context.Context, access TenantAccess, applicationID, id string) (*ApplicationInstance, error)

	ReplaceApplicationRevision(ctx context.Context, access TenantAccess, id string, expected int, spec ApplicationSpec, values map[string]string, key []byte) (int, error)
	SetApplicationServiceIPs(ctx context.Context, access TenantAccess, id string, expected int, ips map[string]string, key []byte) (int, error)
	ImportApplication(ctx context.Context, access TenantAccess, name string, spec ApplicationSpec, values map[string]string, key []byte) (*Application, error)
	ResolveApplicationSecrets(ctx context.Context, access TenantAccess, applicationID string, number int, key []byte) (map[string]string, error)
	DiscardApplication(ctx context.Context, access TenantAccess, applicationID string, expectedRevision int) error
	CreateApplication(ctx context.Context, access TenantAccess, name string, spec ApplicationSpec) (*Application, error)
	AppendApplicationRevision(ctx context.Context, access TenantAccess, applicationID string, expectedRevision int, spec ApplicationSpec) (int, error)
	ListApplications(ctx context.Context, access TenantAccess, offset, limit int) ([]Application, error)
	PreflightApplication(ctx context.Context, access TenantAccess, applicationID string) (*DeploymentPreflight, error)
	PlanDeployment(ctx context.Context, access TenantAccess, applicationID string, request PlanRequest, resolver DigestResolver, key []byte, privateAllowed bool) (*Deployment, error)
	ReadDeployment(ctx context.Context, access TenantAccess, applicationID, id string) (*Deployment, error)
	ApplyDeployment(ctx context.Context, access TenantAccess, applicationID, id, confirm string, key []byte, maxFrameBytes int) (*Deployment, *protocol.DeploymentRequest, error)
	FailDeployment(ctx context.Context, id, detail string) error
	SettleDeployment(ctx context.Context, endpointID string, res protocol.DeploymentResult) error
	RefuseDeploymentResult(ctx context.Context, endpointID, id, detail string) error
	// MarkDeploymentDispatched names the connection an applying deployment is handed to, only
	// while the endpoint row still names it (false otherwise); AbandonDeployments settles that
	// connection's applying rows unknown when it ends.
	MarkDeploymentDispatched(ctx context.Context, id, session string) (bool, error)
	AbandonDeployments(ctx context.Context, session string) (int64, error)
	RemoveApplication(ctx context.Context, access TenantAccess, applicationID string, body RemovalBody) (*Deployment, *protocol.RemovalRequest, error)
	ListDeployments(ctx context.Context, access TenantAccess, applicationID string) ([]Deployment, error)
	ReadApplicationMapping(ctx context.Context, access TenantAccess, applicationID string) (*ApplicationMapping, error)
	ReadImageChecks(ctx context.Context, access TenantAccess, applicationID string) (*UpdateCheck, error)
	// CheckImageUpdateAccess authorizes application.deploy on an application in scope, with
	// no success row; the API calls it before taking the per-application check slot.
	CheckImageUpdateAccess(ctx context.Context, access TenantAccess, applicationID string) error
	// CheckApplicationAccess authorizes action on an application in scope the same way, audited
	// on the application when denied; the API runs it before its runtime gate.
	CheckApplicationAccess(ctx context.Context, access TenantAccess, action permissions.Action, applicationID string) error
	// CheckImageUpdates resolves each mapped service's reference through resolver and replaces
	// the instance's cached checks, audited as application.deploy on <app>/updates.
	CheckImageUpdates(ctx context.Context, access TenantAccess, applicationID string, resolver DigestResolver, key []byte, privateAllowed bool) (*UpdateCheck, error)
	// Update policies (docs/application-schema.md, Update policies): writes under
	// application.policy, reads under application.read. ReadUpdatePolicy returns a nil policy
	// when the application has none.
	PutUpdatePolicy(ctx context.Context, access TenantAccess, applicationID string, input PolicyInput) (*UpdatePolicy, bool, error)
	ReadUpdatePolicy(ctx context.Context, access TenantAccess, applicationID string) (*UpdatePolicy, []PolicyRun, error)
	DeleteUpdatePolicy(ctx context.Context, access TenantAccess, applicationID string) error
	ResumeUpdatePolicy(ctx context.Context, access TenantAccess, applicationID string) (*UpdatePolicy, error)
	ListPolicyRuns(ctx context.Context, access TenantAccess, applicationID string, limit int) ([]PolicyRun, error)
	// The scheduler's side of update policies: trusted, not tenant-scoped. Each run re-authorizes
	// its own steps as the policy's creator.
	SchedulePolicies(ctx context.Context, now time.Time) ([]ScheduledPolicy, error)
	BeginPolicyRun(ctx context.Context, policyID string, occurrence time.Time, correlation string) (string, error)
	FinishPolicyRun(ctx context.Context, runID, outcome, deploymentID, detail string) error
	// ApplyPolicyDeployment is ApplyDeployment that also requires, in its transaction, the policy
	// still active, in apply mode and acting as access.ActorID (ErrPolicyChanged otherwise), and
	// records runID (empty for a rollback) as the run that applied the row.
	ApplyPolicyDeployment(ctx context.Context, access TenantAccess, policyID, runID, applicationID, id, confirm string, key []byte, maxFrameBytes int) (*Deployment, *protocol.DeploymentRequest, error)
	SkipPolicyWindow(ctx context.Context, policyID string, occurrence time.Time, outcome, detail string) error
	// AttachPolicyRunDeployment names the deployment an open run is about to send.
	AttachPolicyRunDeployment(ctx context.Context, runID, deploymentID string) error
	// Health validation (docs/application-schema.md, Health validation): the loop's side, trusted
	// and not tenant-scoped.
	PendingValidations(ctx context.Context) ([]PendingValidation, error)
	BeginObservation(ctx context.Context, deploymentID string, baseline map[string]ServiceBaseline) error
	// FinishValidation reports true when a rollback decision is due.
	FinishValidation(ctx context.Context, deploymentID, verdict, detail string) (bool, error)
	MarkRollbackPlanned(ctx context.Context, deploymentID, rollbackDeploymentID string) error
	MarkRollbackOutcome(ctx context.Context, deploymentID, outcome, detail string) error
	// DecideNamedRollbacks decides every named, undecided rollback whose deployment has settled.
	DecideNamedRollbacks(ctx context.Context) error
	// RollbackTarget authorizes application.deploy as the policy's creator and returns the
	// replaced revision and images, or an ineligibility reason (docs/application-schema.md, Rollback).
	RollbackTarget(ctx context.Context, access TenantAccess, applicationID, deploymentID string) (*Rollback, string, error)
	SetApplicationMapping(ctx context.Context, access TenantAccess, applicationID string, request MappingRequest) error
	// Migrations (docs/application-schema.md, Migration): writes under application.migrate,
	// audited on <app>/migration/<id>; ReadMigration under application.read. The API runs the
	// analyzer between ReadMigrationSource and the write that stores its report.
	ReadMigrationSource(ctx context.Context, access TenantAccess, applicationID, endpointID string) (*MigrationSource, error)
	CreateMigration(ctx context.Context, access TenantAccess, applicationID string, start MigrationStart, analysis MigrationAnalysis) (*ApplicationMigration, error)
	ReadMigration(ctx context.Context, access TenantAccess, applicationID string) (*ApplicationMigration, error)
	// ReadOpenMigration reads the open migration of a source under application.migrate; nil when none.
	ReadOpenMigration(ctx context.Context, access TenantAccess, applicationID string) (*ApplicationMigration, error)
	AnalyzeMigration(ctx context.Context, access TenantAccess, applicationID string, choices MigrationChoices, analysis MigrationAnalysis) (*ApplicationMigration, error)
	CreateMigrationDestination(ctx context.Context, access TenantAccess, applicationID string, key []byte) (*ApplicationMigration, error)
	ConfirmMigration(ctx context.Context, access TenantAccess, applicationID, step, note string) (*ApplicationMigration, error)
	AbandonMigration(ctx context.Context, access TenantAccess, applicationID string) (*ApplicationMigration, error)
	CompareApplication(ctx context.Context, access TenantAccess, applicationID string) (*ApplicationComparison, error)
	ReadApplicationRevision(ctx context.Context, access TenantAccess, applicationID string, number int) (*ApplicationRevision, error)
	ReadOrganization(ctx context.Context, access TenantAccess) (*Organization, error)
	ReadEnvironment(ctx context.Context, access TenantAccess) (*Environment, error)
	ListEnvironments(ctx context.Context, access TenantAccess, offset, limit int) ([]Environment, error)
	AddEnvironment(ctx context.Context, access TenantAccess, name string) (*Environment, error)
	UpdateEnvironment(ctx context.Context, access TenantAccess, name string) error
	RemoveEnvironment(ctx context.Context, access TenantAccess) error
	ReadAudit(ctx context.Context, access TenantAccess, offset, limit int) ([]AuditRecord, error)
	ReadAuditAfter(ctx context.Context, access TenantAccess, afterID int64, limit int) ([]AuditRecord, error)
	ListMembers(ctx context.Context, access TenantAccess, offset, limit int) ([]OrganizationMember, error)
	PutMembership(ctx context.Context, access TenantAccess, userID string, role TenantRole, status string) error
	RemoveMembership(ctx context.Context, access TenantAccess, userID string) error
	CreateServicePairing(ctx context.Context, access TenantAccess) (*ServicePairing, error)
	ClaimServiceToken(ctx context.Context, code, serviceName, ip string) (*ServiceTokenIssue, error)
	AuthenticateServiceToken(ctx context.Context, token, ip string) (*ServiceToken, error)
	// LookupServiceToken is AuthenticateServiceToken without the last-used stamp, for re-checks.
	LookupServiceToken(ctx context.Context, token string) (*ServiceToken, error)
	ListServiceTokens(ctx context.Context, access TenantAccess) ([]ServiceToken, error)
	RevokeServiceToken(ctx context.Context, access TenantAccess, id string) error
	// DenyService writes a denied audit row for a refusal the API decides itself (a service
	// token asking to follow a log); the store's own checks audit their denials in run.
	DenyService(ctx context.Context, access TenantAccess, action permissions.Action, detail string) error
	// RecordServiceTokenReads writes the hourly summary row for one token.
	RecordServiceTokenReads(ctx context.Context, organizationID, tokenID string, reads int) error
	// AI agent (MCP) tokens: service principals with an mcp scope (agent_tokens.go).
	CreateAgentToken(ctx context.Context, access TenantAccess, name, scope string) (*AgentTokenIssue, error)
	ListAgentTokens(ctx context.Context, access TenantAccess) ([]ServiceToken, error)
	SetAgentTokenScope(ctx context.Context, access TenantAccess, id, scope string) error
	RevokeAgentToken(ctx context.Context, access TenantAccess, id string) error
	LookupAgentToken(ctx context.Context, token string, now time.Time) (*ServiceToken, error)
	AuthenticateAgentToken(ctx context.Context, token, ip string, now time.Time) (*ServiceToken, error)
	ExpireIdleAgentTokens(ctx context.Context, now time.Time, id string) ([]ServiceToken, error)
	RecordAgentAction(ctx context.Context, access TenantAccess, action, resource, details string) error
	// Status feeds: secret down-monitoring feed URLs (status_feeds.go).
	CreateStatusFeed(ctx context.Context, access TenantAccess, name string) (*StatusFeedIssue, error)
	ListStatusFeeds(ctx context.Context, access TenantAccess) ([]StatusFeed, error)
	RevokeStatusFeed(ctx context.Context, access TenantAccess, id string) error
	ReadStatusFeed(ctx context.Context, token, ip string, allow func(feedID string) bool) (*StatusReport, error)
	ListRegistries(ctx context.Context, access TenantAccess) ([]Registry, error)
	PutRegistry(ctx context.Context, access TenantAccess, in RegistryInput, key []byte, privateAllowed bool) (*Registry, error)
	DeleteRegistry(ctx context.Context, access TenantAccess, id string) error
	ReadRegistryPolicy(ctx context.Context, access TenantAccess) (RegistryPolicy, error)
	SetAnonymousPull(ctx context.Context, access TenantAccess, enabled bool) error
	// ResolveRegistryAccess decrypts the credential for ref's host under action, the permission
	// of the operation that uses it (registry.read is refused). It audits only denials and
	// failures; callers audit the operation and never return the secret.
	ResolveRegistryAccess(ctx context.Context, access TenantAccess, action permissions.Action, ref string, key []byte, privateAllowed bool) (*RegistryAccess, error)
	// ListMemberOrganizations returns the caller's own active memberships; it is not tenant-scoped.
	ListMemberOrganizations(ctx context.Context, userID string) ([]MemberOrganization, error)
	// Platform administration: trusted, not tenant-scoped; callers enforce the platform admin role.
	// CreateOrganizationWithAdmin returns ErrNotFound (no user), ErrInvalid (user not active)
	// or ErrAlreadyExists (exact name taken).
	CreateOrganizationWithAdmin(ctx context.Context, o *Organization, adminUserID string) error
	ListOrganizations(ctx context.Context) ([]OrganizationSummary, error)

	CheckEnrollmentAccess(ctx context.Context, access TenantAccess) error
	// CreateEnrollmentToken records namespaces (Kubernetes only) for the endpoint it enrolls.
	CreateEnrollmentToken(ctx context.Context, access TenantAccess, runtime, agentImage string, namespaces ...string) (*EnrollmentToken, error)
	// SetEndpointDeployNamespaces replaces a Kubernetes endpoint's namespace list, audited as
	// <endpoint>/manifest under endpoint.enroll.
	SetEndpointDeployNamespaces(ctx context.Context, access TenantAccess, endpointID string, namespaces []string) (*Endpoint, error)
	// Enroll is agent-facing: the token, not a session, selects the tenant.
	Enroll(ctx context.Context, request EnrollmentRequest) (*Endpoint, error)
	ListEndpoints(ctx context.Context, access TenantAccess, offset, limit int) ([]Endpoint, error)
	ReadEndpoint(ctx context.Context, access TenantAccess, endpointID string) (*Endpoint, error)
	ApproveEndpoint(ctx context.Context, access TenantAccess, endpointID, fingerprint string) error
	RejectEndpoint(ctx context.Context, access TenantAccess, endpointID string) error
	RevokeEndpoint(ctx context.Context, access TenantAccess, endpointID string) error
	DeleteEndpoint(ctx context.Context, access TenantAccess, endpointID string) error
	RenameEndpoint(ctx context.Context, access TenantAccess, endpointID, name string) error

	// Agent-facing lifecycle: authenticated by endpoint identity, never by a session.
	AgentIdentity(ctx context.Context, endpointID, fingerprint string) (*AgentIdentity, error)
	RotateEndpointKey(ctx context.Context, endpointID string, newPublicKey, signature []byte, ip string) (string, error)
	AcknowledgeEndpointKey(ctx context.Context, access TenantAccess, endpointID, fingerprint string) error
	RecordEndpointEvent(ctx context.Context, endpoint *Endpoint, severity, kind, details string) error
	AcknowledgeEndpointEvent(ctx context.Context, access TenantAccess, endpointID string, eventID int64) error
	SetEndpointCapabilities(ctx context.Context, endpointID string, capabilities []string) error
	ReadEndpointRaw(ctx context.Context, endpointID string) (*Endpoint, error)
	RecordAgentConnect(ctx context.Context, endpoint *Endpoint, ip, result, details string) error
	TouchEndpoint(ctx context.Context, endpointID string) error
	AcceptInventory(ctx context.Context, endpointID string, generation uint64, observedAt time.Time, snapshot []byte) (bool, error)
	ReadInventory(ctx context.Context, access TenantAccess, endpointID string) (*Inventory, error)
	RecordSamples(ctx context.Context, endpointID string, metrics protocol.Metrics) error
	LatestSamples(ctx context.Context, access TenantAccess, endpointID string) ([]SampleRow, error)
	ReadSamples(ctx context.Context, access TenantAccess, endpointID, containerID string, window time.Duration) ([]SampleRow, error)
	// RollUp summarises ended hours before the raw window drops them; ReadRollups serves the
	// week of history that summary buys.
	// Commands are durable intent: the row exists before the frame is sent, so an operation
	// the control plane loses track of can still be marked unknown rather than vanish.
	CreateCommand(ctx context.Context, access TenantAccess, endpointID, action, containerID, confirm string, expects protocol.Expectation) (*Command, error)
	CheckEndpointAccess(ctx context.Context, access TenantAccess, action permissions.Action, endpointID string) error
	OpenExecTarget(ctx context.Context, access TenantAccess, endpointID, streamID, confirm string, spec protocol.ExecSpec) (string, error)
	OpenLogTarget(ctx context.Context, access TenantAccess, endpointID, identifier string) (*LogTarget, error)
	OpenPodLogTarget(ctx context.Context, access TenantAccess, endpointID string, pod protocol.PodTarget) error
	StillAllowed(ctx context.Context, access TenantAccess, action permissions.Action, endpointID string) error
	MarkCommandDispatched(ctx context.Context, id, session string) (bool, error)
	SettleCommand(ctx context.Context, endpointID, id, outcome, detail string) error
	// Direct commands (container.recreate, container.run) are explicit deployment frames recorded
	// as commands under container.configure and settled from the agent's deployment.result.
	CreateDirectCommand(ctx context.Context, access TenantAccess, endpointID string, dc DirectCommand) (*Command, *protocol.DeploymentRequest, error)
	ResolveDirectImage(ctx context.Context, access TenantAccess, endpointID, reference string, resolver DigestResolver, key []byte, privateAllowed bool) (*protocol.ImagePull, map[string]protocol.RegistryAuth, error)
	SettleDirectCommand(ctx context.Context, endpointID string, res protocol.DeploymentResult) error
	CheckDirectCommand(ctx context.Context, access TenantAccess, endpointID string, dc DirectCommand) error
	// Workload configuration and apply: a cluster workload's pod template, read and applied
	// under container.configure; the apply is a direct command settled from deployment.result.
	CheckWorkloadTarget(ctx context.Context, access TenantAccess, action permissions.Action, endpointID string, ref protocol.WorkloadRef) error
	RecordWorkloadConfigurationRead(ctx context.Context, access TenantAccess, endpointID string, ref protocol.WorkloadRef, unsupported int) error
	CreateWorkloadApply(ctx context.Context, access TenantAccess, endpointID string, w WorkloadApply) (*Command, *protocol.WorkloadApply, error)
	CreateWorkloadRun(ctx context.Context, access TenantAccess, endpointID string, w WorkloadApply) (*Command, *protocol.WorkloadApply, error)
	CheckWorkloadFrame(ctx context.Context, access TenantAccess, endpointID string, w WorkloadApply, create bool) error
	// FailUnsentCommand fails a command of either kind whose frame certainly never left.
	FailUnsentCommand(ctx context.Context, endpointID, id, detail string) error
	AbandonCommands(ctx context.Context, endpointID, session string) (int64, error)
	// ReconcileAfterStart settles every in-flight command as unknown, fails every open policy run,
	// settles validations the previous process left and marks every active endpoint offline with
	// no session; startup only.
	ReconcileAfterStart(ctx context.Context) (int64, error)
	ReadCommand(ctx context.Context, access TenantAccess, endpointID, id string) (*Command, error)
	ListCommands(ctx context.Context, access TenantAccess, endpointID, containerID, reference string, limit int) ([]Command, error)
	RollUp(ctx context.Context, since time.Time) (int64, error)
	ReadRollups(ctx context.Context, access TenantAccess, endpointID, containerID string, window time.Duration) ([]RollupRow, error)
	Prune(ctx context.Context) (int64, error)
	// ClaimEndpointSession names the connection holding an endpoint; MarkEndpointOffline
	// marks it offline only while that connection still holds it.
	ClaimEndpointSession(ctx context.Context, endpointID, session string) error
	MarkEndpointOffline(ctx context.Context, endpointID, session string) error
	EndpointState(ctx context.Context, endpointID string) (string, error)

	Initialize(ctx context.Context) error
	InitializeLocalDocker(ctx context.Context, publicKey []byte) (uint64, error)
	CreateOrganization(ctx context.Context, organization *Organization) error
	GetOrganization(ctx context.Context, organizationID string) (*Organization, error)
	SetMembership(ctx context.Context, membership *OrganizationMembership) error
	GetMembership(ctx context.Context, organizationID, userID string) (*OrganizationMembership, error)
	DeleteMembership(ctx context.Context, organizationID, userID string) error
	CreateEnvironment(ctx context.Context, environment *Environment) error
	GetEnvironment(ctx context.Context, organizationID, environmentID string) (*Environment, error)
	RenameEnvironment(ctx context.Context, organizationID, environmentID, name string) error
	DeleteEnvironment(ctx context.Context, organizationID, environmentID string) error
	CreateOrganizationGroup(ctx context.Context, group *OrganizationGroup) error
	AddOrganizationGroupMember(ctx context.Context, organizationID, groupID, userID string) error
	ListOrganizationGroupMembers(ctx context.Context, organizationID, groupID string) ([]string, error)
	RemoveOrganizationGroupMember(ctx context.Context, organizationID, groupID, userID string) error
}
