package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Migration represents an incremental schema change step.
type Migration struct {
	Version  int
	Name     string
	SQLite   string
	Postgres string
	// Check runs in the migration's transaction before its SQL; an error refuses the migration
	// with nothing altered, and the server does not start.
	Check func(context.Context, *sql.Tx) error
}

// usernameLowerIndex is one statement for both dialects.
const usernameLowerIndex = `CREATE UNIQUE INDEX idx_users_username_lower ON users (LOWER(username));`

// refuseCaseVariantUsernames names every username that differs from another only by case: sign-in
// already matches LOWER(username), so each such group is one login for several accounts, and an
// operator must choose which stays. Groups by lowercase name, each in creation order.
func refuseCaseVariantUsernames(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT LOWER(username), username FROM users WHERE LOWER(username) IN (SELECT LOWER(username) FROM users GROUP BY LOWER(username) HAVING COUNT(*) > 1) ORDER BY created_at, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	groups := map[string][]string{}
	for rows.Next() {
		var lower, name string
		if err := rows.Scan(&lower, &name); err != nil {
			return err
		}
		groups[lower] = append(groups[lower], name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(groups) == 0 {
		return nil
	}
	listed := []string{}
	for _, lower := range slices.Sorted(maps.Keys(groups)) {
		quoted := make([]string, len(groups[lower]))
		for i, name := range groups[lower] {
			quoted[i] = fmt.Sprintf("%q", name)
		}
		listed = append(listed, strings.Join(quoted, ", "))
	}
	return fmt.Errorf("usernames differ only by case: %s; rename or delete one of each pair before upgrading", strings.Join(listed, "; "))
}

var registry = []Migration{
	{
		Version: 1,
		Name:    "initial_schema",
		SQLite: `
CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    email TEXT NOT NULL DEFAULT '',
    display_name TEXT NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT 'user',
    status TEXT NOT NULL DEFAULT 'active',
    sso_provider TEXT NOT NULL DEFAULT 'local',
    sso_subject TEXT NOT NULL DEFAULT '',
    totp_secret_enc TEXT NOT NULL DEFAULT '',
    totp_enabled INTEGER NOT NULL DEFAULT 0,
    recovery_codes_hash TEXT NOT NULL DEFAULT '[]',
    push_device_id TEXT NOT NULL DEFAULT '',
    must_change_password INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    last_login_at DATETIME
);

CREATE INDEX IF NOT EXISTS idx_users_username ON users(username);
CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);
CREATE INDEX IF NOT EXISTS idx_users_sso ON users(sso_provider, sso_subject);

CREATE TABLE IF NOT EXISTS sessions (
    token_hash TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_agent TEXT NOT NULL DEFAULT '',
    ip_address TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    expires_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS device_pairings (
    secret TEXT PRIMARY KEY,
    code TEXT NOT NULL UNIQUE,
    user_id TEXT NOT NULL DEFAULT '',
    device_name TEXT NOT NULL DEFAULT '',
    platform TEXT NOT NULL DEFAULT '',
    push_token TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    created_at DATETIME NOT NULL,
    expires_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_pairings_code ON device_pairings(code);
CREATE INDEX IF NOT EXISTS idx_pairings_expires ON device_pairings(expires_at);

CREATE TABLE IF NOT EXISTS groups (
    id TEXT PRIMARY KEY,
    display_name TEXT NOT NULL UNIQUE,
    external_id TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS group_members (
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
);

CREATE TABLE IF NOT EXISTS audit_records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    resource TEXT NOT NULL DEFAULT '',
    details TEXT NOT NULL DEFAULT '',
    ip_address TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_user_created ON audit_records(user_id, created_at);

CREATE TABLE IF NOT EXISTS server_settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT '',
    updated_at DATETIME NOT NULL
);
`,
		Postgres: `
CREATE TABLE IF NOT EXISTS users (
    id VARCHAR(64) PRIMARY KEY,
    username VARCHAR(128) NOT NULL UNIQUE,
    email VARCHAR(255) NOT NULL DEFAULT '',
    display_name VARCHAR(255) NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL DEFAULT '',
    role VARCHAR(32) NOT NULL DEFAULT 'user',
    status VARCHAR(32) NOT NULL DEFAULT 'active',
    sso_provider VARCHAR(32) NOT NULL DEFAULT 'local',
    sso_subject VARCHAR(255) NOT NULL DEFAULT '',
    totp_secret_enc TEXT NOT NULL DEFAULT '',
    totp_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    recovery_codes_hash TEXT NOT NULL DEFAULT '[]',
    push_device_id VARCHAR(255) NOT NULL DEFAULT '',
    must_change_password BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    last_login_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_users_username ON users(username);
CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);
CREATE INDEX IF NOT EXISTS idx_users_sso ON users(sso_provider, sso_subject);

CREATE TABLE IF NOT EXISTS sessions (
    token_hash VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_agent TEXT NOT NULL DEFAULT '',
    ip_address VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS device_pairings (
    secret VARCHAR(64) PRIMARY KEY,
    code VARCHAR(16) NOT NULL UNIQUE,
    user_id VARCHAR(64) NOT NULL DEFAULT '',
    device_name VARCHAR(255) NOT NULL DEFAULT '',
    platform VARCHAR(32) NOT NULL DEFAULT '',
    push_token TEXT NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_pairings_code ON device_pairings(code);
CREATE INDEX IF NOT EXISTS idx_pairings_expires ON device_pairings(expires_at);

CREATE TABLE IF NOT EXISTS groups (
    id VARCHAR(64) PRIMARY KEY,
    display_name VARCHAR(255) NOT NULL UNIQUE,
    external_id VARCHAR(255) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS group_members (
    group_id VARCHAR(64) NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
);

CREATE TABLE IF NOT EXISTS audit_records (
    id BIGSERIAL PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL DEFAULT '',
    action VARCHAR(64) NOT NULL,
    resource VARCHAR(255) NOT NULL DEFAULT '',
    details TEXT NOT NULL DEFAULT '',
    ip_address VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_user_created ON audit_records(user_id, created_at);

CREATE TABLE IF NOT EXISTS server_settings (
    key VARCHAR(128) PRIMARY KEY,
    value TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL
);
`,
	},
	{
		Version: 2,
		Name:    "one_time_auth_challenges",
		SQLite: `
CREATE TABLE IF NOT EXISTS mfa_challenges (
    token_hash TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mfa_challenges_expires ON mfa_challenges(expires_at);
`,
		Postgres: `
CREATE TABLE IF NOT EXISTS mfa_challenges (
    token_hash VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mfa_challenges_expires ON mfa_challenges(expires_at);
`,
	},
	{
		Version:  3,
		Name:     "totp_last_counter",
		SQLite:   `ALTER TABLE users ADD COLUMN totp_last_counter INTEGER NOT NULL DEFAULT 0;`,
		Postgres: `ALTER TABLE users ADD COLUMN IF NOT EXISTS totp_last_counter BIGINT NOT NULL DEFAULT 0;`,
	},
	{
		Version: 4,
		Name:    "mfa_credential_snapshot",
		SQLite: `DELETE FROM mfa_challenges;
ALTER TABLE mfa_challenges ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';`,
		Postgres: `DELETE FROM mfa_challenges;
ALTER TABLE mfa_challenges ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';`,
	},
	{Version: 5, Name: "tenant_schema", SQLite: `CREATE TABLE organizations (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL CHECK (length(trim(name)) > 0),
 created_at DATETIME NOT NULL
);
CREATE TABLE organization_memberships (
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 role TEXT NOT NULL CHECK (role IN ('organization_admin','environment_admin','operator','developer','read_only')),
 status TEXT NOT NULL CHECK (status IN ('active','disabled')),
 PRIMARY KEY (organization_id, user_id)
);
CREATE INDEX idx_memberships_user ON organization_memberships(user_id);
CREATE TABLE environments (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK (length(trim(name)) > 0),
 UNIQUE (organization_id, id),
 UNIQUE (organization_id, name)
);
CREATE TABLE organization_groups (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK (length(trim(name)) > 0),
 UNIQUE (organization_id, id),
 UNIQUE (organization_id, name)
);
CREATE TABLE organization_group_members (
 organization_id TEXT NOT NULL,
 group_id TEXT NOT NULL,
 user_id TEXT NOT NULL,
 PRIMARY KEY (organization_id, group_id, user_id),
 FOREIGN KEY (organization_id, group_id) REFERENCES organization_groups(organization_id, id) ON DELETE CASCADE,
 FOREIGN KEY (organization_id, user_id) REFERENCES organization_memberships(organization_id, user_id) ON DELETE CASCADE
);
CREATE TABLE tenancy_bootstrap (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 completed_at DATETIME
);
INSERT INTO organizations (id, name, created_at) VALUES ('org_initial', 'Default organization', CURRENT_TIMESTAMP);
INSERT INTO tenancy_bootstrap (id) VALUES (1);
`, Postgres: `CREATE TABLE organizations (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL CHECK (length(trim(name)) > 0),
 created_at TIMESTAMPTZ NOT NULL
);
CREATE TABLE organization_memberships (
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 role TEXT NOT NULL CHECK (role IN ('organization_admin','environment_admin','operator','developer','read_only')),
 status TEXT NOT NULL CHECK (status IN ('active','disabled')),
 PRIMARY KEY (organization_id, user_id)
);
CREATE INDEX idx_memberships_user ON organization_memberships(user_id);
CREATE TABLE environments (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK (length(trim(name)) > 0),
 UNIQUE (organization_id, id),
 UNIQUE (organization_id, name)
);
CREATE TABLE organization_groups (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK (length(trim(name)) > 0),
 UNIQUE (organization_id, id),
 UNIQUE (organization_id, name)
);
CREATE TABLE organization_group_members (
 organization_id TEXT NOT NULL,
 group_id TEXT NOT NULL,
 user_id TEXT NOT NULL,
 PRIMARY KEY (organization_id, group_id, user_id),
 FOREIGN KEY (organization_id, group_id) REFERENCES organization_groups(organization_id, id) ON DELETE CASCADE,
 FOREIGN KEY (organization_id, user_id) REFERENCES organization_memberships(organization_id, user_id) ON DELETE CASCADE
);
CREATE TABLE tenancy_bootstrap (
 id INTEGER PRIMARY KEY CHECK (id = 1),
 completed_at TIMESTAMPTZ
);
INSERT INTO organizations (id, name, created_at) VALUES ('org_initial', 'Default organization', CURRENT_TIMESTAMP);
INSERT INTO tenancy_bootstrap (id) VALUES (1);
`},
	{Version: 6, Name: "scoped_audit", SQLite: `ALTER TABLE audit_records ADD COLUMN scope TEXT NOT NULL DEFAULT 'platform' CHECK (scope IN ('platform','organization'));
ALTER TABLE audit_records ADD COLUMN organization_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_records ADD COLUMN environment_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_records ADD COLUMN correlation_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_records ADD COLUMN result TEXT NOT NULL DEFAULT 'unknown' CHECK (result IN ('unknown','success','denied','failure'));
CREATE INDEX idx_audit_scope_created ON audit_records(organization_id, created_at, id);
`, Postgres: `ALTER TABLE audit_records ADD COLUMN scope TEXT NOT NULL DEFAULT 'platform' CHECK (scope IN ('platform','organization'));
ALTER TABLE audit_records ADD COLUMN organization_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_records ADD COLUMN environment_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_records ADD COLUMN correlation_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_records ADD COLUMN result TEXT NOT NULL DEFAULT 'unknown' CHECK (result IN ('unknown','success','denied','failure'));
CREATE INDEX idx_audit_scope_created ON audit_records(organization_id, created_at, id);
`},
	{Version: 7, Name: "endpoints", SQLite: `CREATE TABLE endpoints (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 environment_id TEXT NOT NULL,
 name TEXT NOT NULL CHECK (length(trim(name)) > 0),
 runtime TEXT NOT NULL CHECK (runtime IN ('docker','kubernetes')),
 state TEXT NOT NULL CHECK (state IN ('pending','approved','active','offline','revoked')),
 facts TEXT NOT NULL DEFAULT '{}',
 created_at DATETIME NOT NULL,
 approved_at DATETIME,
 approved_by TEXT NOT NULL DEFAULT '',
 revoked_at DATETIME,
 last_seen_at DATETIME,
 UNIQUE (organization_id, id),
 UNIQUE (organization_id, name),
 FOREIGN KEY (organization_id, environment_id) REFERENCES environments(organization_id, id) ON DELETE RESTRICT
);
CREATE TABLE endpoint_keys (
 endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 fingerprint TEXT NOT NULL,
 public_key TEXT NOT NULL,
 state TEXT NOT NULL CHECK (state IN ('approved','pending_review','retired')),
 created_at DATETIME NOT NULL,
 acknowledged_at DATETIME,
 retired_at DATETIME,
 PRIMARY KEY (endpoint_id, fingerprint)
);
CREATE TABLE agent_enrollment_tokens (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 runtime TEXT NOT NULL CHECK (runtime IN ('docker','kubernetes')),
 token_hash TEXT NOT NULL UNIQUE,
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 expires_at DATETIME NOT NULL,
 consumed_at DATETIME,
 endpoint_id TEXT NOT NULL DEFAULT '',
 agent_image TEXT NOT NULL DEFAULT '',
 FOREIGN KEY (organization_id, environment_id) REFERENCES environments(organization_id, id) ON DELETE CASCADE
);
`, Postgres: `CREATE TABLE endpoints (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 environment_id TEXT NOT NULL,
 name TEXT NOT NULL CHECK (length(trim(name)) > 0),
 runtime TEXT NOT NULL CHECK (runtime IN ('docker','kubernetes')),
 state TEXT NOT NULL CHECK (state IN ('pending','approved','active','offline','revoked')),
 facts TEXT NOT NULL DEFAULT '{}',
 created_at TIMESTAMPTZ NOT NULL,
 approved_at TIMESTAMPTZ,
 approved_by TEXT NOT NULL DEFAULT '',
 revoked_at TIMESTAMPTZ,
 last_seen_at TIMESTAMPTZ,
 UNIQUE (organization_id, id),
 UNIQUE (organization_id, name),
 FOREIGN KEY (organization_id, environment_id) REFERENCES environments(organization_id, id) ON DELETE RESTRICT
);
CREATE TABLE endpoint_keys (
 endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 fingerprint TEXT NOT NULL,
 public_key TEXT NOT NULL,
 state TEXT NOT NULL CHECK (state IN ('approved','pending_review','retired')),
 created_at TIMESTAMPTZ NOT NULL,
 acknowledged_at TIMESTAMPTZ,
 retired_at TIMESTAMPTZ,
 PRIMARY KEY (endpoint_id, fingerprint)
);
CREATE TABLE agent_enrollment_tokens (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 runtime TEXT NOT NULL CHECK (runtime IN ('docker','kubernetes')),
 token_hash TEXT NOT NULL UNIQUE,
 created_by TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 expires_at TIMESTAMPTZ NOT NULL,
 consumed_at TIMESTAMPTZ,
 endpoint_id TEXT NOT NULL DEFAULT '',
 agent_image TEXT NOT NULL DEFAULT '',
 FOREIGN KEY (organization_id, environment_id) REFERENCES environments(organization_id, id) ON DELETE CASCADE
);
`},
	{Version: 8, Name: "endpoint_inventory", SQLite: `ALTER TABLE endpoints ADD COLUMN inventory_generation INTEGER NOT NULL DEFAULT 0;
`, Postgres: `ALTER TABLE endpoints ADD COLUMN inventory_generation BIGINT NOT NULL DEFAULT 0;
`},
	{Version: 9, Name: "endpoint_events", SQLite: `CREATE TABLE endpoint_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 severity TEXT NOT NULL CHECK (severity IN ('info','high')),
 kind TEXT NOT NULL,
 details TEXT NOT NULL DEFAULT '',
 created_at DATETIME NOT NULL,
 acknowledged_at DATETIME
);
CREATE INDEX idx_endpoint_events_endpoint ON endpoint_events(endpoint_id, created_at);
CREATE TABLE endpoint_capabilities (
 endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 capability TEXT NOT NULL,
 PRIMARY KEY (endpoint_id, capability)
);
`, Postgres: `CREATE TABLE endpoint_events (
 id BIGSERIAL PRIMARY KEY,
 endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 severity TEXT NOT NULL CHECK (severity IN ('info','high')),
 kind TEXT NOT NULL,
 details TEXT NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL,
 acknowledged_at TIMESTAMPTZ
);
CREATE INDEX idx_endpoint_events_endpoint ON endpoint_events(endpoint_id, created_at);
CREATE TABLE endpoint_capabilities (
 endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 capability TEXT NOT NULL,
 PRIMARY KEY (endpoint_id, capability)
);
`},
	{Version: 10, Name: "endpoint_inventory", SQLite: `CREATE TABLE endpoint_inventory (
 endpoint_id TEXT PRIMARY KEY REFERENCES endpoints(id) ON DELETE CASCADE,
 generation INTEGER NOT NULL,
 observed_at DATETIME NOT NULL,
 received_at DATETIME NOT NULL,
 snapshot TEXT NOT NULL
);
`, Postgres: `CREATE TABLE endpoint_inventory (
 endpoint_id TEXT PRIMARY KEY REFERENCES endpoints(id) ON DELETE CASCADE,
 generation BIGINT NOT NULL,
 observed_at TIMESTAMPTZ NOT NULL,
 received_at TIMESTAMPTZ NOT NULL,
 snapshot TEXT NOT NULL
);
`},
	{Version: 11, Name: "endpoint_events_open_unique", SQLite: `CREATE UNIQUE INDEX idx_endpoint_events_open ON endpoint_events(endpoint_id, kind) WHERE acknowledged_at IS NULL;`, Postgres: `CREATE UNIQUE INDEX idx_endpoint_events_open ON endpoint_events(endpoint_id, kind) WHERE acknowledged_at IS NULL;`},
	{Version: 12, Name: "container_samples", SQLite: `CREATE TABLE container_samples (
 endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 container_id TEXT NOT NULL,
 observed_at DATETIME NOT NULL,
 cpu_percent REAL NOT NULL,
 memory_bytes INTEGER NOT NULL,
 memory_limit INTEGER NOT NULL,
 rx_bytes INTEGER NOT NULL,
 tx_bytes INTEGER NOT NULL,
 pids INTEGER NOT NULL,
 PRIMARY KEY (endpoint_id, container_id, observed_at)
);
CREATE INDEX idx_container_samples_observed ON container_samples(observed_at);
`, Postgres: `CREATE TABLE container_samples (
 endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
 container_id TEXT NOT NULL,
 observed_at TIMESTAMPTZ NOT NULL,
 cpu_percent DOUBLE PRECISION NOT NULL,
 memory_bytes BIGINT NOT NULL,
 memory_limit BIGINT NOT NULL,
 rx_bytes BIGINT NOT NULL,
 tx_bytes BIGINT NOT NULL,
 pids BIGINT NOT NULL,
 PRIMARY KEY (endpoint_id, container_id, observed_at)
);
CREATE INDEX idx_container_samples_observed ON container_samples(observed_at);
`},
	{Version: 13, Name: "container_samples_endpoint_time", SQLite: `CREATE INDEX idx_container_samples_endpoint_time ON container_samples(endpoint_id, observed_at, container_id);`, Postgres: `CREATE INDEX idx_container_samples_endpoint_time ON container_samples(endpoint_id, observed_at, container_id);`},
	// -1 is "the runtime did not say", which existing rows cannot distinguish from zero either.
	{Version: 14, Name: "container_samples_restarts", SQLite: `ALTER TABLE container_samples ADD COLUMN restart_count INTEGER NOT NULL DEFAULT -1;`, Postgres: `ALTER TABLE container_samples ADD COLUMN restart_count BIGINT NOT NULL DEFAULT -1;`},
	{Version: 15, Name: "container_rollups", SQLite: `CREATE TABLE container_rollups (
  endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
  container_id TEXT NOT NULL,
  hour DATETIME NOT NULL,
  samples INTEGER NOT NULL,
  cpu_avg REAL NOT NULL,
  cpu_max REAL NOT NULL,
  memory_avg INTEGER NOT NULL,
  memory_max INTEGER NOT NULL,
  rx_bytes INTEGER NOT NULL,
  tx_bytes INTEGER NOT NULL,
  pids_max INTEGER NOT NULL,
  restart_count INTEGER NOT NULL,
  PRIMARY KEY (endpoint_id, container_id, hour)
);
CREATE INDEX idx_container_rollups_hour ON container_rollups(endpoint_id, hour);
`, Postgres: `CREATE TABLE container_rollups (
  endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
  container_id TEXT NOT NULL,
  hour TIMESTAMPTZ NOT NULL,
  samples INTEGER NOT NULL,
  cpu_avg DOUBLE PRECISION NOT NULL,
  cpu_max DOUBLE PRECISION NOT NULL,
  memory_avg BIGINT NOT NULL,
  memory_max BIGINT NOT NULL,
  rx_bytes BIGINT NOT NULL,
  tx_bytes BIGINT NOT NULL,
  pids_max BIGINT NOT NULL,
  restart_count BIGINT NOT NULL,
  PRIMARY KEY (endpoint_id, container_id, hour)
);
CREATE INDEX idx_container_rollups_hour ON container_rollups(endpoint_id, hour);
`},
	{Version: 16, Name: "endpoint_commands", SQLite: `CREATE TABLE endpoint_commands (
  id TEXT PRIMARY KEY,
  endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
  organization_id TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  request_id TEXT NOT NULL,
  action TEXT NOT NULL,
  container_id TEXT NOT NULL,
  expects TEXT NOT NULL,
  deadline DATETIME NOT NULL,
  outcome TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  created_at DATETIME NOT NULL,
  dispatched_at DATETIME,
  settled_at DATETIME
);
CREATE INDEX idx_endpoint_commands_endpoint ON endpoint_commands(endpoint_id, created_at);
`, Postgres: `CREATE TABLE endpoint_commands (
  id TEXT PRIMARY KEY,
  endpoint_id TEXT NOT NULL REFERENCES endpoints(id) ON DELETE CASCADE,
  organization_id TEXT NOT NULL,
  environment_id TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  request_id TEXT NOT NULL,
  action TEXT NOT NULL,
  container_id TEXT NOT NULL,
  expects TEXT NOT NULL,
  deadline TIMESTAMPTZ NOT NULL,
  outcome TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL,
  dispatched_at TIMESTAMPTZ,
  settled_at TIMESTAMPTZ
);
CREATE INDEX idx_endpoint_commands_endpoint ON endpoint_commands(endpoint_id, created_at);
`},
	{Version: 17, Name: "endpoint_command_reference", SQLite: `ALTER TABLE endpoint_commands ADD COLUMN reference TEXT NOT NULL DEFAULT '';`, Postgres: `ALTER TABLE endpoint_commands ADD COLUMN reference TEXT NOT NULL DEFAULT '';`},
	{Version: 18, Name: "application_revisions", SQLite: `CREATE TABLE applications (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 name TEXT NOT NULL,
 latest_revision INTEGER NOT NULL CHECK(latest_revision BETWEEN 1 AND 100),
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 UNIQUE(organization_id, environment_id, name),
 UNIQUE(organization_id, environment_id, id),
 FOREIGN KEY(organization_id, environment_id) REFERENCES environments(organization_id, id) ON DELETE RESTRICT
);
CREATE TABLE application_revisions (
 id TEXT PRIMARY KEY,
 application_id TEXT NOT NULL,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 number INTEGER NOT NULL CHECK(number BETWEEN 1 AND 100),
 spec TEXT NOT NULL,
 digest TEXT NOT NULL,
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 UNIQUE(application_id, number),
 FOREIGN KEY(organization_id, environment_id, application_id) REFERENCES applications(organization_id, environment_id, id) ON DELETE RESTRICT
);
CREATE INDEX idx_applications_org ON applications(organization_id);
`, Postgres: `CREATE TABLE applications (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 name TEXT NOT NULL,
 latest_revision INTEGER NOT NULL CHECK(latest_revision BETWEEN 1 AND 100),
 created_by TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 UNIQUE(organization_id, environment_id, name),
 UNIQUE(organization_id, environment_id, id),
 FOREIGN KEY(organization_id, environment_id) REFERENCES environments(organization_id, id) ON DELETE RESTRICT
);
CREATE TABLE application_revisions (
 id TEXT PRIMARY KEY,
 application_id TEXT NOT NULL,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 number INTEGER NOT NULL CHECK(number BETWEEN 1 AND 100),
 spec TEXT NOT NULL,
 digest TEXT NOT NULL,
 created_by TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 UNIQUE(application_id, number),
 FOREIGN KEY(organization_id, environment_id, application_id) REFERENCES applications(organization_id, environment_id, id) ON DELETE RESTRICT
);
CREATE INDEX idx_applications_org ON applications(organization_id);
`},
	{Version: 19, Name: "audit_resource_bound", SQLite: `CREATE TRIGGER audit_resource_bound BEFORE INSERT ON audit_records
 WHEN length(CAST(NEW.resource AS BLOB))>255 BEGIN SELECT RAISE(ABORT,'audit resource exceeds 255 bytes'); END;`, Postgres: `ALTER TABLE audit_records ADD CONSTRAINT audit_resource_bound CHECK(octet_length(resource)<=255) NOT VALID;`},
	{Version: 20, Name: "application_revision_secrets", SQLite: `ALTER TABLE application_revisions ADD COLUMN secrets_enc TEXT NOT NULL DEFAULT '';`, Postgres: `ALTER TABLE application_revisions ADD COLUMN secrets_enc TEXT NOT NULL DEFAULT '';`},
	{Version: 21, Name: "application_adoption", SQLite: `CREATE UNIQUE INDEX idx_endpoint_scope ON endpoints(organization_id,environment_id,id);
CREATE TABLE application_instances (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL UNIQUE,
 endpoint_id TEXT NOT NULL,
 project TEXT NOT NULL,
 revision INTEGER NOT NULL,
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 UNIQUE(endpoint_id,project),
 UNIQUE(id,endpoint_id),
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE RESTRICT,
 FOREIGN KEY(organization_id,environment_id,endpoint_id) REFERENCES endpoints(organization_id,environment_id,id) ON DELETE RESTRICT,
 FOREIGN KEY(application_id,revision) REFERENCES application_revisions(application_id,number) ON DELETE RESTRICT
);
CREATE TABLE application_resources (
 instance_id TEXT NOT NULL,
 endpoint_id TEXT NOT NULL,
 container_id TEXT NOT NULL,
 name TEXT NOT NULL,
 image_id TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 PRIMARY KEY(endpoint_id,container_id),
 FOREIGN KEY(instance_id,endpoint_id) REFERENCES application_instances(id,endpoint_id) ON DELETE CASCADE
);
CREATE INDEX idx_application_resources_instance ON application_resources(instance_id);
`, Postgres: `CREATE UNIQUE INDEX idx_endpoint_scope ON endpoints(organization_id,environment_id,id);
CREATE TABLE application_instances (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL UNIQUE,
 endpoint_id TEXT NOT NULL,
 project TEXT NOT NULL,
 revision INTEGER NOT NULL,
 created_by TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 UNIQUE(endpoint_id,project),
 UNIQUE(id,endpoint_id),
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE RESTRICT,
 FOREIGN KEY(organization_id,environment_id,endpoint_id) REFERENCES endpoints(organization_id,environment_id,id) ON DELETE RESTRICT,
 FOREIGN KEY(application_id,revision) REFERENCES application_revisions(application_id,number) ON DELETE RESTRICT
);
CREATE TABLE application_resources (
 instance_id TEXT NOT NULL,
 endpoint_id TEXT NOT NULL,
 container_id TEXT NOT NULL,
 name TEXT NOT NULL,
 image_id TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 PRIMARY KEY(endpoint_id,container_id),
 FOREIGN KEY(instance_id,endpoint_id) REFERENCES application_instances(id,endpoint_id) ON DELETE CASCADE
);
CREATE INDEX idx_application_resources_instance ON application_resources(instance_id);
`},
	{Version: 22, Name: "application_service_mapping", SQLite: `ALTER TABLE application_instances ADD COLUMN mapping_version INTEGER NOT NULL DEFAULT 0 CHECK(mapping_version BETWEEN 0 AND 1000000000);
ALTER TABLE application_instances ADD COLUMN mapped_revision INTEGER NOT NULL DEFAULT 0 CHECK(mapped_revision BETWEEN 0 AND 100);
ALTER TABLE application_resources ADD COLUMN service_name TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_application_service ON application_resources(instance_id,service_name) WHERE service_name<>'';
`, Postgres: `ALTER TABLE application_instances ADD COLUMN mapping_version INTEGER NOT NULL DEFAULT 0 CHECK(mapping_version BETWEEN 0 AND 1000000000);
ALTER TABLE application_instances ADD COLUMN mapped_revision INTEGER NOT NULL DEFAULT 0 CHECK(mapped_revision BETWEEN 0 AND 100);
ALTER TABLE application_resources ADD COLUMN service_name TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_application_service ON application_resources(instance_id,service_name) WHERE service_name<>'';
`},
	{Version: 23, Name: "deployment_plans", SQLite: `CREATE TABLE deployments (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 instance_id TEXT NOT NULL UNIQUE,
 endpoint_id TEXT NOT NULL,
 project TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('planned')),
 revision INTEGER NOT NULL CHECK(revision BETWEEN 1 AND 100),
 spec_digest TEXT NOT NULL,
 mapping_version INTEGER NOT NULL CHECK(mapping_version BETWEEN 1 AND 1000000000),
 plan TEXT NOT NULL CHECK(length(plan)<=65536),
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 expires_at DATETIME NOT NULL,
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE CASCADE
);
CREATE INDEX idx_deployments_application ON deployments(application_id,created_at);
`, Postgres: `CREATE TABLE deployments (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 instance_id TEXT NOT NULL UNIQUE,
 endpoint_id TEXT NOT NULL,
 project TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('planned')),
 revision INTEGER NOT NULL CHECK(revision BETWEEN 1 AND 100),
 spec_digest TEXT NOT NULL,
 mapping_version INTEGER NOT NULL CHECK(mapping_version BETWEEN 1 AND 1000000000),
 plan TEXT NOT NULL CHECK(length(plan)<=65536),
 created_by TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 expires_at TIMESTAMPTZ NOT NULL,
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE CASCADE
);
CREATE INDEX idx_deployments_application ON deployments(application_id,created_at);
`},
	{Version: 24, Name: "deployment_apply", SQLite: `CREATE TABLE deployments_new (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 instance_id TEXT NOT NULL,
 endpoint_id TEXT NOT NULL,
 project TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('planned','applying','succeeded','failed','denied','timed_out','unknown')),
 revision INTEGER NOT NULL CHECK(revision BETWEEN 1 AND 100),
 spec_digest TEXT NOT NULL,
 mapping_version INTEGER NOT NULL CHECK(mapping_version BETWEEN 1 AND 1000000000),
 plan TEXT NOT NULL CHECK(length(plan)<=65536),
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 expires_at DATETIME NOT NULL,
 applied_by TEXT NOT NULL DEFAULT '',
 applied_at DATETIME,
 deadline DATETIME,
 settled_at DATETIME,
 detail TEXT NOT NULL DEFAULT '',
 result TEXT NOT NULL DEFAULT '' CHECK(length(result)<=163840),
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE CASCADE
);
INSERT INTO deployments_new (id,organization_id,environment_id,application_id,instance_id,endpoint_id,project,state,revision,spec_digest,mapping_version,plan,created_by,created_at,expires_at) SELECT id,organization_id,environment_id,application_id,instance_id,endpoint_id,project,state,revision,spec_digest,mapping_version,plan,created_by,created_at,expires_at FROM deployments;
DROP TABLE deployments;
ALTER TABLE deployments_new RENAME TO deployments;
CREATE INDEX idx_deployments_application ON deployments(application_id,created_at);
CREATE UNIQUE INDEX idx_deployments_live ON deployments(instance_id) WHERE state IN ('planned','applying');
ALTER TABLE application_instances ADD COLUMN current_revision INTEGER NOT NULL DEFAULT 0 CHECK(current_revision BETWEEN 0 AND 100);
ALTER TABLE application_instances ADD COLUMN previous_revision INTEGER NOT NULL DEFAULT 0 CHECK(previous_revision BETWEEN 0 AND 100);
`, Postgres: `ALTER TABLE deployments DROP CONSTRAINT deployments_instance_id_key;
ALTER TABLE deployments DROP CONSTRAINT deployments_state_check;
ALTER TABLE deployments ADD CONSTRAINT deployments_state_check CHECK(state IN ('planned','applying','succeeded','failed','denied','timed_out','unknown'));
ALTER TABLE deployments ADD COLUMN applied_by TEXT NOT NULL DEFAULT '', ADD COLUMN applied_at TIMESTAMPTZ, ADD COLUMN deadline TIMESTAMPTZ, ADD COLUMN settled_at TIMESTAMPTZ, ADD COLUMN detail TEXT NOT NULL DEFAULT '', ADD COLUMN result TEXT NOT NULL DEFAULT '' CHECK(length(result)<=163840);
CREATE UNIQUE INDEX idx_deployments_live ON deployments(instance_id) WHERE state IN ('planned','applying');
ALTER TABLE application_instances ADD COLUMN current_revision INTEGER NOT NULL DEFAULT 0 CHECK(current_revision BETWEEN 0 AND 100), ADD COLUMN previous_revision INTEGER NOT NULL DEFAULT 0 CHECK(previous_revision BETWEEN 0 AND 100);
`},
	// A removal may run on an instance never mapped (mapping_version 0); an apply row may not.
	{Version: 25, Name: "deployment_history", SQLite: `CREATE TABLE deployments_new (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 instance_id TEXT NOT NULL,
 endpoint_id TEXT NOT NULL,
 project TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('planned','applying','succeeded','failed','denied','timed_out','unknown')),
 revision INTEGER NOT NULL CHECK(revision BETWEEN 1 AND 100),
 spec_digest TEXT NOT NULL,
 mapping_version INTEGER NOT NULL CHECK(mapping_version BETWEEN 0 AND 1000000000 AND (kind='remove' OR mapping_version>=1)),
 plan TEXT NOT NULL CHECK(length(plan)<=65536),
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 expires_at DATETIME NOT NULL,
 applied_by TEXT NOT NULL DEFAULT '',
 applied_at DATETIME,
 deadline DATETIME,
 settled_at DATETIME,
 detail TEXT NOT NULL DEFAULT '',
 result TEXT NOT NULL DEFAULT '' CHECK(length(result)<=163840),
 kind TEXT NOT NULL DEFAULT 'apply' CHECK(kind IN ('apply','remove')),
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE CASCADE
);
INSERT INTO deployments_new (id,organization_id,environment_id,application_id,instance_id,endpoint_id,project,state,revision,spec_digest,mapping_version,plan,created_by,created_at,expires_at,applied_by,applied_at,deadline,settled_at,detail,result) SELECT id,organization_id,environment_id,application_id,instance_id,endpoint_id,project,state,revision,spec_digest,mapping_version,plan,created_by,created_at,expires_at,applied_by,applied_at,deadline,settled_at,detail,result FROM deployments;
DROP TABLE deployments;
ALTER TABLE deployments_new RENAME TO deployments;
CREATE INDEX idx_deployments_application ON deployments(application_id,created_at);
CREATE UNIQUE INDEX idx_deployments_live ON deployments(instance_id) WHERE state IN ('planned','applying');
ALTER TABLE applications ADD COLUMN removed_at DATETIME;
`, Postgres: `ALTER TABLE deployments ADD COLUMN kind TEXT NOT NULL DEFAULT 'apply' CHECK(kind IN ('apply','remove'));
ALTER TABLE deployments DROP CONSTRAINT deployments_mapping_version_check;
ALTER TABLE deployments ADD CONSTRAINT deployments_mapping_version_check CHECK(mapping_version BETWEEN 0 AND 1000000000 AND (kind='remove' OR mapping_version>=1));
ALTER TABLE applications ADD COLUMN removed_at TIMESTAMPTZ;
`},
	{Version: 26, Name: "registries", SQLite: `CREATE TABLE registries (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 host TEXT NOT NULL,
 name TEXT NOT NULL,
 username TEXT NOT NULL DEFAULT '',
 credential_enc TEXT NOT NULL DEFAULT '',
 allow_private INTEGER NOT NULL DEFAULT 0 CHECK(allow_private IN (0,1)),
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 updated_at DATETIME NOT NULL,
 UNIQUE(organization_id, host)
);
ALTER TABLE organizations ADD COLUMN anonymous_pull_enabled INTEGER NOT NULL DEFAULT 0 CHECK(anonymous_pull_enabled IN (0,1));
`, Postgres: `CREATE TABLE registries (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 host TEXT NOT NULL,
 name TEXT NOT NULL,
 username TEXT NOT NULL DEFAULT '',
 credential_enc TEXT NOT NULL DEFAULT '',
 allow_private BOOLEAN NOT NULL DEFAULT false,
 created_by TEXT NOT NULL,
 created_at TIMESTAMPTZ NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL,
 UNIQUE(organization_id, host)
);
ALTER TABLE organizations ADD COLUMN anonymous_pull_enabled BOOLEAN NOT NULL DEFAULT false;
`},
	{Version: 27, Name: "image_checks", SQLite: `CREATE TABLE image_checks (
 instance_id TEXT NOT NULL REFERENCES application_instances(id) ON DELETE CASCADE,
 service_name TEXT NOT NULL,
 reference TEXT NOT NULL,
 local_digest TEXT NOT NULL DEFAULT '',
 remote_digest TEXT NOT NULL DEFAULT '',
 verdict TEXT NOT NULL CHECK(verdict IN ('current','update_available','pinned','unknown_local','registry_error')),
 detail TEXT NOT NULL DEFAULT '',
 checked_at DATETIME NOT NULL,
 PRIMARY KEY (instance_id, service_name)
);
`, Postgres: `CREATE TABLE image_checks (
 instance_id TEXT NOT NULL REFERENCES application_instances(id) ON DELETE CASCADE,
 service_name TEXT NOT NULL,
 reference TEXT NOT NULL,
 local_digest TEXT NOT NULL DEFAULT '',
 remote_digest TEXT NOT NULL DEFAULT '',
 verdict TEXT NOT NULL CHECK(verdict IN ('current','update_available','pinned','unknown_local','registry_error')),
 detail TEXT NOT NULL DEFAULT '',
 checked_at TIMESTAMPTZ NOT NULL,
 PRIMARY KEY (instance_id, service_name)
);
`},
	{Version: 28, Name: "organizations_name_unique", SQLite: `CREATE UNIQUE INDEX idx_organizations_name ON organizations(name);`, Postgres: `CREATE UNIQUE INDEX idx_organizations_name ON organizations(name);`},
	{Version: 29, Name: "deployment_correlation", SQLite: `ALTER TABLE deployments ADD COLUMN correlation_id TEXT NOT NULL DEFAULT '';`, Postgres: `ALTER TABLE deployments ADD COLUMN correlation_id TEXT NOT NULL DEFAULT '';`},
	{Version: 30, Name: "users_username_lower_unique", Check: refuseCaseVariantUsernames, SQLite: usernameLowerIndex, Postgres: usernameLowerIndex},
	// Update policies and their runs. outcome is empty while a run is in flight; UNIQUE (policy_id,
	// occurrence) makes one attempt per window across restarts and ticks.
	{Version: 31, Name: "update_policies", SQLite: `CREATE TABLE update_policies (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL UNIQUE,
 created_by TEXT NOT NULL CHECK(length(created_by) BETWEEN 1 AND 255),
 mode TEXT NOT NULL CHECK(mode IN ('apply','plan_only')),
 timezone TEXT NOT NULL CHECK(length(timezone) BETWEEN 1 AND 64),
 weekdays TEXT NOT NULL CHECK(length(weekdays) BETWEEN 1 AND 13),
 start_minute INTEGER NOT NULL CHECK(start_minute BETWEEN 0 AND 1425),
 end_minute INTEGER NOT NULL CHECK(end_minute BETWEEN 15 AND 1440 AND end_minute-start_minute>=15),
 status TEXT NOT NULL CHECK(status IN ('active','paused')),
 paused_reason TEXT NOT NULL DEFAULT '' CHECK(length(paused_reason)<=255),
 consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK(consecutive_failures>=0),
 created_at DATETIME NOT NULL,
 updated_at DATETIME NOT NULL,
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE CASCADE
);
CREATE INDEX idx_update_policies_status ON update_policies(status,created_at);
CREATE TABLE policy_runs (
 id TEXT PRIMARY KEY,
 policy_id TEXT NOT NULL REFERENCES update_policies(id) ON DELETE CASCADE,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 occurrence DATETIME NOT NULL,
 started_at DATETIME NOT NULL,
 finished_at DATETIME,
 outcome TEXT NOT NULL DEFAULT '' CHECK(outcome IN ('','skipped_missed','skipped_busy','no_update','planned','applied','blocked','failed','paused')),
 deployment_id TEXT,
 detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=255),
 correlation_id TEXT NOT NULL CHECK(length(correlation_id) BETWEEN 1 AND 64),
 UNIQUE(policy_id,occurrence)
);
CREATE INDEX idx_policy_runs_open ON policy_runs(outcome) WHERE outcome='';
`, Postgres: `CREATE TABLE update_policies (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL UNIQUE,
 created_by TEXT NOT NULL CHECK(length(created_by) BETWEEN 1 AND 255),
 mode TEXT NOT NULL CHECK(mode IN ('apply','plan_only')),
 timezone TEXT NOT NULL CHECK(length(timezone) BETWEEN 1 AND 64),
 weekdays TEXT NOT NULL CHECK(length(weekdays) BETWEEN 1 AND 13),
 start_minute INTEGER NOT NULL CHECK(start_minute BETWEEN 0 AND 1425),
 end_minute INTEGER NOT NULL CHECK(end_minute BETWEEN 15 AND 1440 AND end_minute-start_minute>=15),
 status TEXT NOT NULL CHECK(status IN ('active','paused')),
 paused_reason TEXT NOT NULL DEFAULT '' CHECK(length(paused_reason)<=255),
 consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK(consecutive_failures>=0),
 created_at TIMESTAMPTZ NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL,
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE CASCADE
);
CREATE INDEX idx_update_policies_status ON update_policies(status,created_at);
CREATE TABLE policy_runs (
 id TEXT PRIMARY KEY,
 policy_id TEXT NOT NULL REFERENCES update_policies(id) ON DELETE CASCADE,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 occurrence TIMESTAMPTZ NOT NULL,
 started_at TIMESTAMPTZ NOT NULL,
 finished_at TIMESTAMPTZ,
 outcome TEXT NOT NULL DEFAULT '' CHECK(outcome IN ('','skipped_missed','skipped_busy','no_update','planned','applied','blocked','failed','paused')),
 deployment_id TEXT,
 detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=255),
 correlation_id TEXT NOT NULL CHECK(length(correlation_id) BETWEEN 1 AND 64),
 UNIQUE(policy_id,occurrence)
);
CREATE INDEX idx_policy_runs_open ON policy_runs(outcome) WHERE outcome='';
`},
	// Health validation of every succeeded apply. A validation goes with its deployment. A policy
	// deleted after the settle leaves the validation automated with no run to act for; one deleted
	// before it takes the run, so the apply settles as manual.
	{Version: 32, Name: "deployment_validations", SQLite: `CREATE TABLE deployment_validations (
 deployment_id TEXT PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 instance_id TEXT NOT NULL,
 endpoint_id TEXT NOT NULL,
 policy_run_id TEXT REFERENCES policy_runs(id) ON DELETE SET NULL,
 automated INTEGER NOT NULL CHECK(automated IN (0,1)),
 is_rollback INTEGER NOT NULL DEFAULT 0 CHECK(is_rollback IN (0,1)),
 phase TEXT NOT NULL CHECK(phase IN ('grace','observing','done')),
 started_at DATETIME NOT NULL,
 observe_until DATETIME NOT NULL,
 verdict TEXT NOT NULL DEFAULT '' CHECK(verdict IN ('','healthy','unhealthy','exited','restarting','unverifiable','changed')),
 detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=255),
 baseline TEXT NOT NULL DEFAULT '' CHECK(length(baseline)<=32768),
 rollback_deployment_id TEXT,
 rollback_outcome TEXT NOT NULL DEFAULT '' CHECK(rollback_outcome IN ('','applied','ineligible','failed')),
 rollback_detail TEXT NOT NULL DEFAULT '' CHECK(length(rollback_detail)<=255),
 correlation_id TEXT NOT NULL CHECK(length(correlation_id) BETWEEN 1 AND 64),
 finished_at DATETIME,
 CHECK(policy_run_id IS NULL OR automated=1)
);
CREATE INDEX idx_deployment_validations_phase ON deployment_validations(phase,started_at);
CREATE INDEX idx_deployment_validations_instance ON deployment_validations(instance_id);
CREATE UNIQUE INDEX idx_deployment_validations_rollback ON deployment_validations(rollback_deployment_id) WHERE rollback_deployment_id IS NOT NULL;
`, Postgres: `CREATE TABLE deployment_validations (
 deployment_id TEXT PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 instance_id TEXT NOT NULL,
 endpoint_id TEXT NOT NULL,
 policy_run_id TEXT REFERENCES policy_runs(id) ON DELETE SET NULL,
 automated INTEGER NOT NULL CHECK(automated IN (0,1)),
 is_rollback INTEGER NOT NULL DEFAULT 0 CHECK(is_rollback IN (0,1)),
 phase TEXT NOT NULL CHECK(phase IN ('grace','observing','done')),
 started_at TIMESTAMPTZ NOT NULL,
 observe_until TIMESTAMPTZ NOT NULL,
 verdict TEXT NOT NULL DEFAULT '' CHECK(verdict IN ('','healthy','unhealthy','exited','restarting','unverifiable','changed')),
 detail TEXT NOT NULL DEFAULT '' CHECK(length(detail)<=255),
 baseline TEXT NOT NULL DEFAULT '' CHECK(length(baseline)<=32768),
 rollback_deployment_id TEXT,
 rollback_outcome TEXT NOT NULL DEFAULT '' CHECK(rollback_outcome IN ('','applied','ineligible','failed')),
 rollback_detail TEXT NOT NULL DEFAULT '' CHECK(length(rollback_detail)<=255),
 correlation_id TEXT NOT NULL CHECK(length(correlation_id) BETWEEN 1 AND 64),
 finished_at TIMESTAMPTZ,
 CHECK(policy_run_id IS NULL OR automated=1)
);
CREATE INDEX idx_deployment_validations_phase ON deployment_validations(phase,started_at);
CREATE INDEX idx_deployment_validations_instance ON deployment_validations(instance_id);
CREATE UNIQUE INDEX idx_deployment_validations_rollback ON deployment_validations(rollback_deployment_id) WHERE rollback_deployment_id IS NOT NULL;
`},
	// The policy run that applied a deployment, written only by ApplyPolicyDeployment: automation
	// is a fact of the apply, so a run's plan applied by hand stays manual.
	{Version: 33, Name: "deployment_policy_run", SQLite: `ALTER TABLE deployments ADD COLUMN policy_run_id TEXT REFERENCES policy_runs(id) ON DELETE SET NULL;`, Postgres: `ALTER TABLE deployments ADD COLUMN policy_run_id TEXT REFERENCES policy_runs(id) ON DELETE SET NULL;`},
	{Version: 34, Name: "kubernetes_namespaces", SQLite: kubernetesNamespaces, Postgres: kubernetesNamespaces},
	{Version: 35, Name: "application_migrations", SQLite: applicationMigrations, Postgres: strings.ReplaceAll(applicationMigrations, "DATETIME", "TIMESTAMPTZ")},
	{Version: 36, Name: "service_tokens", SQLite: serviceTokens, Postgres: strings.ReplaceAll(serviceTokens, "DATETIME", "TIMESTAMPTZ")},
	{Version: 37, Name: "pairing_secret_only", SQLite: pairingSecretOnlySQLite, Postgres: pairingSecretOnlyPostgres},
	// A direct recreate or run keeps the agent's step table, bounded like deployments.result, and
	// the container it made, so that container's Activity lists it.
	{Version: 38, Name: "endpoint_command_result", SQLite: commandResult, Postgres: commandResult},
	{Version: 39, Name: "sso_identities", SQLite: ssoIdentities, Postgres: ssoIdentities},
	{Version: 40, Name: "pairing_secret_hash", SQLite: pairingSecretHashSQLite, Postgres: strings.ReplaceAll(pairingSecretHashSQLite, "DATETIME", "TIMESTAMPTZ")},
	{Version: 41, Name: "directory_events", SQLite: directoryEvents, Postgres: directoryEvents},
	// Node health derived once per accepted snapshot, so an endpoint list decodes no snapshot.
	// Rows from before it read unknown until the endpoint's next report.
	{Version: 42, Name: "inventory_cluster_health", SQLite: inventoryClusterHealth, Postgres: inventoryClusterHealth},
	{Version: 43, Name: "drop_scim_groups", SQLite: dropSCIMGroups, Postgres: dropSCIMGroups},
	{Version: 44, Name: "suite_operations", SQLite: suiteOperations, Postgres: strings.ReplaceAll(suiteOperations, "DATETIME", "TIMESTAMPTZ")},
	// AI agent (MCP) tokens share the service principal machinery; the scope keeps the two
	// credentials apart. Existing rows are kyPulse's.
	{Version: 45, Name: "agent_token_scope", SQLite: agentTokenScope, Postgres: agentTokenScope},
	// A session and an MFA transaction remember the provider login they came from, so a
	// back-channel logout can end it. sso_logouts fences an ended login, and
	// sso_subject_logouts a subject's logins issued before cutoff, against a callback in flight.
	// Sessions and MFA transactions from before it carry no provider login, so no logout could
	// reach them: those that may have come from a provider are ended here, once, on upgrade.
	{Version: 46, Name: "backchannel_logout", SQLite: backchannelLogout, Postgres: strings.ReplaceAll(backchannelLogout, "DATETIME", "TIMESTAMPTZ")},
	// A status feed is its own credential, not a service_tokens scope: agent-token queries
	// treat every non-pulse scope as an agent token.
	{Version: 47, Name: "status_feeds", SQLite: statusFeeds, Postgres: strings.ReplaceAll(statusFeeds, "DATETIME", "TIMESTAMPTZ")},
	// A provider MFA transaction carries the subject it proved, so the session it completes is
	// checked against that identity, not any link at the provider. Pending provider transactions
	// (five minutes) from before it carry none and are ended once.
	{Version: 48, Name: "mfa_challenge_subject", SQLite: mfaChallengeSubject, Postgres: mfaChallengeSubject},
	// Each agent connection has a session ID. The endpoint row names the connection that holds
	// it, and a command or deployment names the connection it was handed to, so a connection's
	// late end can mark offline or abandon only its own. Rows from before it carry '' and match
	// no connection: commands in flight are settled at start, applying deployments by their
	// deadline sweep, and an endpoint by its next connection.
	{Version: 49, Name: "agent_sessions", SQLite: agentSessions, Postgres: agentSessions},
}

const agentSessions = `ALTER TABLE endpoints ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
ALTER TABLE endpoint_commands ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
ALTER TABLE deployments ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_endpoint_commands_session ON endpoint_commands(session_id) WHERE session_id <> '';
CREATE INDEX idx_deployments_session ON deployments(session_id) WHERE session_id <> '';`

const mfaChallengeSubject = `DELETE FROM mfa_challenges WHERE sso_provider <> '';
ALTER TABLE mfa_challenges ADD COLUMN sso_subject TEXT NOT NULL DEFAULT '';`

const statusFeeds = `CREATE TABLE status_feeds (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
 token_hash TEXT NOT NULL UNIQUE,
 created_by TEXT NOT NULL DEFAULT '',
 created_at DATETIME NOT NULL,
 last_used_at DATETIME,
 last_ip TEXT NOT NULL DEFAULT '',
 revoked_at DATETIME,
 revoked_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_status_feeds_org ON status_feeds(organization_id);`

// A linked local account's password session is indistinguishable from its provider session,
// so it signs in again too. A pending MFA transaction lives five minutes; all of them go.
const backchannelLogout = `DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE sso_provider <> 'local')
 OR user_id IN (SELECT user_id FROM user_sso_identities);
DELETE FROM mfa_challenges;
ALTER TABLE sessions ADD COLUMN sso_provider TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN sso_sid TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_sessions_sso_sid ON sessions(sso_provider, sso_sid) WHERE sso_sid <> '';
ALTER TABLE mfa_challenges ADD COLUMN sso_provider TEXT NOT NULL DEFAULT '';
ALTER TABLE mfa_challenges ADD COLUMN sso_sid TEXT NOT NULL DEFAULT '';
ALTER TABLE mfa_challenges ADD COLUMN sso_issued_at DATETIME;
CREATE TABLE sso_logouts (
    provider TEXT NOT NULL,
    sid TEXT NOT NULL,
    expires_at DATETIME NOT NULL,
    PRIMARY KEY (provider, sid)
);
CREATE TABLE sso_subject_logouts (
    provider TEXT NOT NULL,
    subject TEXT NOT NULL,
    cutoff DATETIME NOT NULL,
    expires_at DATETIME NOT NULL,
    PRIMARY KEY (provider, subject)
);`

const agentTokenScope = `ALTER TABLE service_tokens ADD COLUMN scope TEXT NOT NULL DEFAULT 'pulse' CHECK(scope IN ('pulse','mcp:read','mcp:operate'));`

// One row per operation KyYard asked the suite runner for, refused ones included. The actor has
// no foreign key, like audit rows: deleting an account keeps the history.
const suiteOperations = `CREATE TABLE suite_operations (
 id TEXT PRIMARY KEY CHECK(length(id)=36),
 actor_id TEXT NOT NULL,
 kind TEXT NOT NULL CHECK(kind IN ('install','uninstall','unmanage','upgrade')),
 apps TEXT NOT NULL CHECK(length(apps)<=4096),
 target TEXT NOT NULL DEFAULT '' CHECK(length(target)<=64),
 state TEXT NOT NULL CHECK(state IN ('running','succeeded','failed','unknown')),
 started_at DATETIME NOT NULL,
 finished_at DATETIME,
 snapshot TEXT NOT NULL DEFAULT '' CHECK(length(snapshot)<=2097152),
 error_code TEXT NOT NULL DEFAULT '' CHECK(length(error_code)<=64)
);`

// The retired global SCIM groups never conferred tenant access and nothing reads them; they
// are identity data with no purpose left.
const dropSCIMGroups = `DROP TABLE IF EXISTS group_members;
DROP TABLE IF EXISTS groups;`

// A signed directory event applies once (its ID is kept while its timestamp is acceptable) and
// never after a newer one for the same subject (one watermark per subject, kept for good).
const directoryEvents = `CREATE TABLE directory_events (
 provider TEXT NOT NULL CHECK(length(provider) BETWEEN 1 AND 64),
 event_id TEXT NOT NULL CHECK(length(event_id) BETWEEN 1 AND 128),
 event_at BIGINT NOT NULL,
 PRIMARY KEY(provider, event_id)
);
CREATE INDEX idx_directory_events_at ON directory_events(event_at);
CREATE TABLE directory_subjects (
 provider TEXT NOT NULL CHECK(length(provider) BETWEEN 1 AND 64),
 subject TEXT NOT NULL CHECK(length(subject) BETWEEN 1 AND 255),
 event_at BIGINT NOT NULL,
 PRIMARY KEY(provider, subject)
);`

// Like every other bearer secret, a pairing secret is stored only as its SHA-256. Pending
// pairings live 90 seconds, so dropping them on upgrade loses nothing.
const pairingSecretHashSQLite = `
DROP TABLE IF EXISTS device_pairings;
CREATE TABLE device_pairings (
    secret_hash TEXT PRIMARY KEY,
    user_id TEXT NOT NULL DEFAULT '',
    device_name TEXT NOT NULL DEFAULT '',
    platform TEXT NOT NULL DEFAULT '',
    push_token TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    created_at DATETIME NOT NULL,
    expires_at DATETIME NOT NULL
);
CREATE INDEX idx_pairings_expires ON device_pairings(expires_at);
`

const inventoryClusterHealth = `ALTER TABLE endpoint_inventory ADD COLUMN cluster_health TEXT NOT NULL DEFAULT '';`

// Existing external accounts keep their identity; explicit links are additive to local accounts.
const ssoIdentities = `CREATE TABLE user_sso_identities (
 provider TEXT NOT NULL CHECK(length(provider) BETWEEN 1 AND 64),
 subject TEXT NOT NULL CHECK(length(subject) BETWEEN 1 AND 255),
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 PRIMARY KEY(provider, subject),
 UNIQUE(user_id, provider)
);
INSERT INTO user_sso_identities (provider, subject, user_id)
 SELECT sso_provider, sso_subject, id FROM users WHERE sso_subject <> '' AND sso_provider <> 'local';`

const commandResult = `ALTER TABLE endpoint_commands ADD COLUMN result TEXT NOT NULL DEFAULT '' CHECK(length(result)<=163840);
ALTER TABLE endpoint_commands ADD COLUMN result_container_id TEXT NOT NULL DEFAULT '';`

// Pairings live 90 seconds, so dropping pending rows on upgrade loses nothing. Only the
// 24-byte QR secret redeems a pairing; the guessable 6-digit code column goes.
const pairingSecretOnlySQLite = `
DROP TABLE IF EXISTS device_pairings;
CREATE TABLE device_pairings (
    secret TEXT PRIMARY KEY,
    user_id TEXT NOT NULL DEFAULT '',
    device_name TEXT NOT NULL DEFAULT '',
    platform TEXT NOT NULL DEFAULT '',
    push_token TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    created_at DATETIME NOT NULL,
    expires_at DATETIME NOT NULL
);
CREATE INDEX idx_pairings_expires ON device_pairings(expires_at);
`

const pairingSecretOnlyPostgres = `
DROP TABLE IF EXISTS device_pairings;
CREATE TABLE device_pairings (
    secret VARCHAR(64) PRIMARY KEY,
    user_id VARCHAR(64) NOT NULL DEFAULT '',
    device_name VARCHAR(255) NOT NULL DEFAULT '',
    platform VARCHAR(32) NOT NULL DEFAULT '',
    push_token TEXT NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_pairings_expires ON device_pairings(expires_at);
`

// serviceTokens holds another Ky product's read-only credential for one organization, and
// the single-use six-digit pairing codes that mint them. Only hashes are stored.
const serviceTokens = `CREATE TABLE service_tokens (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
 token_hash TEXT NOT NULL UNIQUE,
 created_by TEXT NOT NULL DEFAULT '',
 created_at DATETIME NOT NULL,
 last_used_at DATETIME,
 last_ip TEXT NOT NULL DEFAULT '',
 revoked_at DATETIME,
 revoked_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_service_tokens_org ON service_tokens(organization_id);
CREATE TABLE service_token_pairings (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
 code_hash TEXT NOT NULL,
 created_by TEXT NOT NULL,
 created_at DATETIME NOT NULL,
 expires_at DATETIME NOT NULL,
 consumed_at DATETIME
);
CREATE INDEX idx_service_token_pairings_code ON service_token_pairings(code_hash);
`

// kubernetesNamespaces stores the namespaces a cluster's manifest grants writes in (a JSON list,
// on the token until enrollment copies it to the endpoint) and the namespace an instance maps to,
// empty for a Docker instance.
const kubernetesNamespaces = `ALTER TABLE agent_enrollment_tokens ADD COLUMN deploy_namespaces TEXT NOT NULL DEFAULT '[]';
ALTER TABLE endpoints ADD COLUMN deploy_namespaces TEXT NOT NULL DEFAULT '[]';
ALTER TABLE application_instances ADD COLUMN namespace TEXT NOT NULL DEFAULT '';
`

// applicationMigrations records a migration from a Docker source to a destination application on
// a cluster: at most one open per source, the analyzed revision and report, the storage choices,
// and who confirmed validation and cutover. The destination is referenced by ID alone, so its
// deletion clears the link and leaves the tenant columns; every deployment of an open
// migration's destination names it.
const applicationMigrations = `CREATE TABLE application_migrations (
 id TEXT PRIMARY KEY,
 organization_id TEXT NOT NULL,
 environment_id TEXT NOT NULL,
 application_id TEXT NOT NULL,
 destination_application_id TEXT REFERENCES applications(id) ON DELETE SET NULL,
 destination_endpoint_id TEXT NOT NULL,
 namespace TEXT NOT NULL CHECK(length(namespace) BETWEEN 1 AND 63),
 status TEXT NOT NULL CHECK(status IN ('analyzed','destination_created','validated','cutover_confirmed','abandoned')),
 source_revision INTEGER NOT NULL CHECK(source_revision BETWEEN 1 AND 100),
 ready INTEGER NOT NULL CHECK(ready IN (0,1)),
 report TEXT NOT NULL CHECK(length(report) BETWEEN 2 AND 65536),
 choices TEXT NOT NULL DEFAULT '{}' CHECK(length(choices)<=16384),
 created_by TEXT NOT NULL CHECK(length(created_by) BETWEEN 1 AND 255),
 created_at DATETIME NOT NULL,
 updated_at DATETIME NOT NULL,
 validated_by TEXT NOT NULL DEFAULT '' CHECK(length(validated_by)<=255),
 validated_at DATETIME,
 validated_note TEXT NOT NULL DEFAULT '' CHECK(length(validated_note)<=500),
 confirmed_by TEXT NOT NULL DEFAULT '' CHECK(length(confirmed_by)<=255),
 confirmed_at DATETIME,
 cutover_note TEXT NOT NULL DEFAULT '' CHECK(length(cutover_note)<=500),
 FOREIGN KEY(organization_id,environment_id,application_id) REFERENCES applications(organization_id,environment_id,id) ON DELETE CASCADE,
 FOREIGN KEY(organization_id,environment_id,destination_endpoint_id) REFERENCES endpoints(organization_id,environment_id,id) ON DELETE RESTRICT
);
CREATE UNIQUE INDEX application_migrations_open ON application_migrations(application_id) WHERE status NOT IN ('cutover_confirmed','abandoned');
CREATE INDEX idx_application_migrations_destination ON application_migrations(destination_application_id);
ALTER TABLE deployments ADD COLUMN migration_id TEXT REFERENCES application_migrations(id) ON DELETE SET NULL;
`

// migrationLockKey is the PostgreSQL session advisory lock namespace serializing migrators
// per schema (keyed with hashtext(current_schema())). Distinct from the audit lock's 7345103
// namespace so the two can never collide, while separate schemas migrate concurrently.
const migrationLockKey = 7345104

// Latest returns the highest registered migration version: the schema this binary runs.
func Latest() int {
	latest := 0
	for _, m := range registry {
		latest = max(latest, m.Version)
	}
	return latest
}

// Run executes all pending migrations for the specified database driver.
func Run(ctx context.Context, db *sql.DB, driver string) error {
	driver = strings.ToLower(driver)
	if driver == "postgresql" {
		driver = "postgres"
	}

	// Every statement runs on one connection: on PostgreSQL it holds the advisory lock that
	// keeps a second server's migrator out until this one is done.
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("failed to reserve a migration connection: %w", err)
	}
	defer conn.Close()
	if driver == "postgres" {
		if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1::int, hashtext(COALESCE(current_schema(), '')))", migrationLockKey); err != nil {
			return fmt.Errorf("failed to take the migration lock: %w", err)
		}
		defer conn.ExecContext(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1::int, hashtext(COALESCE(current_schema(), '')))", migrationLockKey)
	}

	// Create schema_migrations table
	initTableQuery := `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    applied_at DATETIME NOT NULL
);`
	if driver == "postgres" {
		initTableQuery = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version INTEGER PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    applied_at TIMESTAMPTZ NOT NULL
);`
	}

	if _, err := conn.ExecContext(ctx, initTableQuery); err != nil {
		return fmt.Errorf("failed to init schema_migrations: %w", err)
	}

	// An older binary must not serve a schema it has never read (a downgrade, or a restore
	// onto an older build); migrating forward is the only direction Run knows.
	var applied int
	if err := conn.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&applied); err != nil {
		return fmt.Errorf("failed to read schema version: %w", err)
	}
	if applied > Latest() {
		return fmt.Errorf("database schema version %d is newer than this binary (%d)", applied, Latest())
	}

	for _, m := range registry {
		var exists int
		err := conn.QueryRowContext(ctx, "SELECT COUNT(1) FROM schema_migrations WHERE version = $1", m.Version).Scan(&exists)
		if err != nil {
			// Try SQLite positional ? parameter if $1 failed
			err = conn.QueryRowContext(ctx, "SELECT COUNT(1) FROM schema_migrations WHERE version = ?", m.Version).Scan(&exists)
			if err != nil {
				return fmt.Errorf("failed to check migration version %d: %w", m.Version, err)
			}
		}

		if exists > 0 {
			continue
		}

		ddl := m.SQLite
		if driver == "postgres" {
			ddl = m.Postgres
		}

		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("failed to begin migration tx for v%d: %w", m.Version, err)
		}

		// Claiming the version is the first statement, so on SQLite it takes the write lock
		// before anything is read; a concurrent migrator waits here, then finds it taken.
		recordQuery := "INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?) ON CONFLICT (version) DO NOTHING"
		if driver == "postgres" {
			recordQuery = "INSERT INTO schema_migrations (version, name, applied_at) VALUES ($1, $2, $3) ON CONFLICT (version) DO NOTHING"
		}
		claimed, err := tx.ExecContext(ctx, recordQuery, m.Version, m.Name, time.Now().UTC())
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("failed to record migration v%d: %w", m.Version, err)
		}
		if n, err := claimed.RowsAffected(); err != nil || n == 0 {
			_ = tx.Rollback()
			if err != nil {
				return fmt.Errorf("failed to record migration v%d: %w", m.Version, err)
			}
			continue
		}

		if m.Check != nil {
			if err := m.Check(ctx, tx); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migration v%d (%s) refused: %w", m.Version, m.Name, err)
			}
		}

		if _, err := tx.ExecContext(ctx, ddl); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("failed executing migration v%d (%s): %w", m.Version, m.Name, err)
		}

		if err := tx.Commit(); err != nil {
			return fmt.Errorf("failed to commit migration v%d: %w", m.Version, err)
		}
	}

	return nil
}
