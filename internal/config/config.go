package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/crypto"
	"github.com/Busnes-app/kyyard-server/internal/suite"
)

// Config encapsulates all runtime configuration for kyyard-server.
type Config struct {
	Server    ServerConfig    `json:"server"`
	Database  DatabaseConfig  `json:"database"`
	Security  SecurityConfig  `json:"security"`
	SSO       SSOConfig       `json:"sso"`
	SCIM      SCIMConfig      `json:"scim"`
	Backup    BackupConfig    `json:"backup"`
	Registry  RegistryConfig  `json:"registry"`
	Container ContainerConfig `json:"container"`
	Captcha   CaptchaConfig   `json:"captcha"`
	Suite     SuiteConfig     `json:"suite"`
}

// ServerConfig defines HTTP and network settings.
type ServerConfig struct {
	Host         string `json:"host"`
	Port         int    `json:"port"`
	AppURL       string `json:"app_url"`
	AppName      string `json:"app_name"`
	DockerSocket string `json:"docker_socket"`
	// AgentImage overrides installed-image discovery with a digest-pinned remote image.
	AgentImage   string        `json:"agent_image"`
	ReadTimeout  time.Duration `json:"read_timeout"`
	WriteTimeout time.Duration `json:"write_timeout"`
}

// maxDiskBudget is a petabyte: past this the value is a typo, not a policy, and an operator
// who means "no limit" has 0 for that.
const maxDiskBudget = 1 << 50

// DefaultSQLiteDiskBudget is the SQLite retention budget: below the 256 MiB one backup capsule
// holds, so a database kept to it can still be backed up (owner decision, Q6 A; the refusal of a
// larger budget while backups are on is backup.BudgetFits, which needs the saved schedule).
// PostgreSQL is not in capsules and keeps the 2 GiB default.
const DefaultSQLiteDiskBudget = 192 << 20

// DatabaseConfig holds connection settings for pluggable storage (SQLite, PostgreSQL, MySQL).
type DatabaseConfig struct {
	Driver  string `json:"driver"` // "sqlite", "postgres", "mysql"
	DSN     string `json:"dsn"`    // Connection string or file path
	DataDir string `json:"data_dir"`
	// DiskBudget bounds what telemetry may occupy (docs/retention-policy.md). Zero disables
	// the check; the default is the documented 2 GiB.
	DiskBudget int64 `json:"disk_budget"`
	// SampleCeiling bounds stored metric rows per endpoint (docs/retention-policy.md). Zero
	// means the built-in default; it is configured once, before the store opens.
	SampleCeiling   int           `json:"sample_ceiling"`
	MaxOpenConns    int           `json:"max_open_conns"`
	MaxIdleConns    int           `json:"max_idle_conns"`
	ConnMaxLifetime time.Duration `json:"conn_max_lifetime"`
}

// SecurityConfig holds encryption keys, cookie secrets, and session settings.
type SecurityConfig struct {
	SessionSecret string `json:"-"`
	EncryptionKey []byte `json:"-"` // 32 bytes for AES-256-GCM; never serialised
	InstanceKey   []byte `json:"-"` // 32-byte Ed25519 seed; reserved for control-plane identity
	CookieSecure  bool   `json:"cookie_secure"`
	CookieDomain  string `json:"cookie_domain"`
	SessionTTL    time.Duration
	// TrustedProxies is the parsed KY_TRUSTED_PROXIES allowlist. Only a request whose peer
	// address falls inside it may speak for a client other than itself.
	TrustedProxies []netip.Prefix `json:"-"`
	// SSOStartPerMinute is KY_RATE_LIMIT_SSO_START_PER_MINUTE: the SSO sign-in starts one
	// address (IPv4, or IPv6 /64) may begin per minute. Also sets the in-flight cap (twice it).
	SSOStartPerMinute int `json:"sso_start_per_minute"`
}

// DefaultSSOStartPerMinute lets an office of 200 behind one NAT address sign in within a minute.
const DefaultSSOStartPerMinute = 300

// SSOConfig holds identity provider and federation parameters.
type SSOConfig struct {
	Enabled             bool   `json:"enabled"`
	KySignOnIssuer      string `json:"kysignon_issuer"`
	KySignOnClientID    string `json:"kysignon_client_id"`
	KySignOnSecret      string `json:"kysignon_secret"`
	KySignOnHMACSecret  string `json:"kysignon_hmac_secret"`
	GenericOIDCIssuer   string `json:"generic_oidc_issuer"`
	GenericOIDCClientID string `json:"generic_oidc_client_id"`
	GenericOIDCSecret   string `json:"generic_oidc_secret"`
	SAMLEntityID        string `json:"saml_entity_id"`
	SAMLMetadataURL     string `json:"saml_metadata_url"`
	AutoProvision       bool   `json:"auto_provision"`
}

// SCIMConfig holds settings for RFC 7643/7644 inbound user provisioning.
type SCIMConfig struct {
	Enabled     bool   `json:"enabled"`
	BearerToken string `json:"bearer_token"`
}

// BackupConfig holds parameters for KyBackup capsules & recovery drills.
type BackupConfig struct {
	Dir string `json:"dir"`
	// Keep is how many capsule generations recoveryclient retains; it refuses values below 1.
	Keep int `json:"keep"`
	// DepositInterval is how often a paired instance seals and deposits a capsule to
	// KyRecovery. Zero disables the schedule; deposits then happen only on request.
	DepositInterval time.Duration `json:"deposit_interval"`
	// AllowPrivateRecovery admits private and CGNAT KyRecovery destinations (HTTPS still
	// required). Off by default: KyRecovery destinations must be public.
	AllowPrivateRecovery bool `json:"allow_private_recovery"`
}

// RegistryConfig holds the operator's limits on organization registries.
type RegistryConfig struct {
	// AllowPrivate lets organization admins set allow_private on a registry, admitting
	// private and CGNAT destinations. Off by default: a tenant must not reach the server's network.
	AllowPrivate bool `json:"allow_private"`
}

// ContainerConfig holds the operator's limits on direct container edits.
type ContainerConfig struct {
	// AllowPrivileged lets a container recreate or run set host-level settings: privileged,
	// devices, security options, capabilities beyond Docker's defaults, the host's or another
	// container's network, or a bind of a system path (anything under /etc but a few read-only
	// files) or a .ssh directory. Off by default: with it, container.configure
	// is root on the host.
	AllowPrivileged bool `json:"allow_privileged"`
}

// SuiteConfig locates the suite runner KyQuickStart's hand-off installs beside KyYard.
type SuiteConfig struct {
	// RunnerSocket is the runner's Unix socket; empty turns suite management off.
	RunnerSocket string `json:"runner_socket"`
}

// CaptchaConfig holds the sign-in challenge settings.
type CaptchaConfig struct {
	Provider      string `json:"provider"` // "pow" or "none"
	DifficultyPoW int    `json:"difficulty_pow"`
}

// DefaultPoWDifficulty is the proof of work's search space; the browser tries half of it on
// average. Below MinPoWDifficulty the puzzle costs a script nothing.
const (
	DefaultPoWDifficulty = 100000
	MinPoWDifficulty     = 10000
)

// InitialAdminPasswordFile, under DataDir, holds a generated bootstrap password until the
// admin replaces it.
const InitialAdminPasswordFile = "initial-admin-password"

// MinDepositInterval is the shortest schedule accepted: each run snapshots the whole database
// and uploads it, and KyRecovery admits 60 deposits per token per 15 minutes.
const MinDepositInterval = 15 * time.Minute

// DefaultAppName is the service name an unconfigured instance runs under. Capsules are sealed
// under it, so the restore CLI has to agree with it without loading a whole Config.
const DefaultAppName = "KyYard"

// DefaultPort is where KyYard listens when nothing says otherwise. It is deliberately not one
// of the ports every other self-hosted tool wants: a homelab runs several, and a default that
// collides is a setup step for everybody rather than a convenience for anybody.
const DefaultPort = 9273

// A mutable tag would let the registry decide what runs as root on every enrolled host.
var agentImageRef = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?(:[0-9]+)?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)+@sha256:[0-9a-f]{64}$`)

// IsPinnedAgentImage applies the same immutable-reference policy to defaults and overrides.
func IsPinnedAgentImage(image string) bool { return agentImageRef.MatchString(image) }

// LoadFromEnv initializes a Config from environment variables and defaults.
func LoadFromEnv() (*Config, error) {
	kysignonHMAC := getEnv("KY_KYSIGNON_HMAC_SECRET", "")
	if kysignonHMAC != "" && len(kysignonHMAC) < crypto.MinHMACKeyBytes {
		return nil, fmt.Errorf("KY_KYSIGNON_HMAC_SECRET must contain at least %d bytes", crypto.MinHMACKeyBytes)
	}
	port, portErr := strconv.Atoi(getEnv("KY_PORT", getEnv("PORT", strconv.Itoa(DefaultPort))))
	host := getEnv("KY_HOST", "127.0.0.1")
	appURL := getEnv("KY_APP_URL", fmt.Sprintf("http://localhost:%d", port))
	appName := getEnv("KY_APP_NAME", DefaultAppName)
	agentImage := getEnv("KY_AGENT_IMAGE", "")
	if agentImage != "" && !IsPinnedAgentImage(agentImage) {
		return nil, fmt.Errorf("KY_AGENT_IMAGE: must be a digest-pinned reference like ghcr.io/org/kyyard-agent@sha256:<64 hex>, never a tag")
	}

	if portErr != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("KY_PORT: must be between 1 and 65535")
	}
	trustedProxies, err := ParseTrustedProxies(getEnv("KY_TRUSTED_PROXIES", ""))
	if err != nil {
		return nil, fmt.Errorf("KY_TRUSTED_PROXIES: %w", err)
	}
	advertised, err := url.Parse(appURL)
	if err != nil || advertised.Hostname() == "" || (advertised.Scheme != "http" && advertised.Scheme != "https") || advertised.User != nil || (advertised.Path != "" && advertised.Path != "/") || advertised.RawQuery != "" || advertised.ForceQuery || advertised.Fragment != "" || advertised.Opaque != "" {
		return nil, fmt.Errorf("KY_APP_URL: use an http(s) origin without credentials, path, query or fragment")
	}
	if p := advertised.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("KY_APP_URL: invalid port")
		}
	}
	advertised.Host = strings.ToLower(advertised.Host)
	if strings.HasSuffix(advertised.Host, ":") {
		return nil, fmt.Errorf("KY_APP_URL: invalid empty port")
	}
	if (advertised.Scheme == "https" && advertised.Port() == "443") || (advertised.Scheme == "http" && advertised.Port() == "80") {
		advertised.Host = advertised.Hostname()
		if strings.Contains(advertised.Host, ":") {
			advertised.Host = "[" + advertised.Host + "]"
		}
	}
	// A URL is advertised as an origin, matching the browser's Origin header.
	advertised.Path = ""
	appURL = advertised.String()
	secure := advertised.Scheme == "https"
	if !secure {
		bind, err := netip.ParseAddr(host)
		if (err != nil || !bind.IsLoopback()) && !getEnvBool("KY_ALLOW_PLAINTEXT_BIND", false) {
			return nil, fmt.Errorf("KY_HOST: plaintext outside a literal loopback address requires KY_ALLOW_PLAINTEXT_BIND=true; keep the published port on loopback or configure an HTTPS reverse proxy")
		}
		addr, _ := netip.ParseAddr(advertised.Hostname())
		if advertised.Hostname() != "localhost" && !addr.IsLoopback() {
			return nil, fmt.Errorf("KY_APP_URL: HTTP is only for localhost or loopback; remote access requires HTTPS through a reverse proxy and KY_TRUSTED_PROXIES")
		}
	} else if len(trustedProxies) == 0 {
		return nil, fmt.Errorf("KY_TRUSTED_PROXIES: HTTPS requires the TLS reverse proxy's explicit IP or CIDR")
	}
	if raw := getEnv("KY_COOKIE_SECURE", ""); raw != "" && getEnvBool("KY_COOKIE_SECURE", secure) != secure {
		return nil, fmt.Errorf("KY_COOKIE_SECURE: must match the KY_APP_URL scheme (true for HTTPS, false for loopback HTTP)")
	}

	driver := strings.ToLower(getEnv("KY_DB_DRIVER", "sqlite"))
	dataDir := getEnv("KY_DATA_DIR", "./data")
	defaultDSN := fmt.Sprintf("%s/ky_server.db?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)", dataDir)
	if driver == "postgres" || driver == "postgresql" {
		driver = "postgres"
		defaultDSN = "postgres://postgres:postgres@localhost:5432/ky_server?sslmode=disable"
	}
	defaultBudget := 2 << 30
	if driver == "sqlite" {
		defaultBudget = DefaultSQLiteDiskBudget
	}
	diskBudget := int64(getEnvInt("KY_RETENTION_DISK_BUDGET", defaultBudget))
	// A negative budget would disable the control as quietly as zero does, and zero is the
	// documented way to say so. An absurd one would only ever be a typo.
	if diskBudget < 0 {
		return nil, fmt.Errorf("KY_RETENTION_DISK_BUDGET: must not be negative (0 disables the check), got %d", diskBudget)
	}
	if diskBudget > maxDiskBudget {
		return nil, fmt.Errorf("KY_RETENTION_DISK_BUDGET: %d is larger than any real disk; use 0 to disable the check", diskBudget)
	}
	dsn := getEnv("KY_DB_DSN", defaultDSN)

	if err := secureDataDir(dataDir); err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	sessionKey, err := loadKey(dataDir, "session.key", "KY_SESSION_SECRET")
	if err != nil {
		return nil, err
	}
	encryptionKey, err := loadKey(dataDir, "encryption.key", "KY_ENCRYPTION_KEY")
	if err != nil {
		return nil, err
	}
	instanceKey, err := loadKey(dataDir, "instance.key", "")
	if err != nil {
		return nil, err
	}

	depositInterval, err := getEnvDuration("KY_BACKUP_DEPOSIT_INTERVAL", 24*time.Hour)
	if err != nil {
		return nil, fmt.Errorf("KY_BACKUP_DEPOSIT_INTERVAL: %w", err)
	}
	if depositInterval != 0 && depositInterval < MinDepositInterval {
		return nil, fmt.Errorf("KY_BACKUP_DEPOSIT_INTERVAL: %s is below the %s minimum (0 disables)", depositInterval, MinDepositInterval)
	}

	// Only "pow" is verified; any other name would silently mean no challenge at all.
	captchaProvider := getEnv("KY_CAPTCHA_PROVIDER", "pow")
	if captchaProvider != "pow" && captchaProvider != "none" {
		return nil, fmt.Errorf("KY_CAPTCHA_PROVIDER: %q is not supported; use \"pow\" or \"none\"", captchaProvider)
	}
	powDifficulty := getEnvInt("KY_CAPTCHA_POW_DIFFICULTY", DefaultPoWDifficulty)
	if powDifficulty < MinPoWDifficulty {
		return nil, fmt.Errorf("KY_CAPTCHA_POW_DIFFICULTY: must be at least %d, got %d", MinPoWDifficulty, powDifficulty)
	}

	runnerSocket := getEnv("KY_SUITE_RUNNER_SOCKET", "")
	if runnerSocket != "" {
		if err := suite.CheckSocketPath(runnerSocket); err != nil {
			return nil, fmt.Errorf("KY_SUITE_RUNNER_SOCKET: %w", err)
		}
	}

	backupKeep := getEnvInt("KY_BACKUP_KEEP", 7)
	if backupKeep < 1 {
		return nil, fmt.Errorf("KY_BACKUP_KEEP: must be at least 1, got %d", backupKeep)
	}

	ssoStartPerMinute := DefaultSSOStartPerMinute
	if raw := strings.TrimSpace(getEnv("KY_RATE_LIMIT_SSO_START_PER_MINUTE", "")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("KY_RATE_LIMIT_SSO_START_PER_MINUTE: must be a whole number of at least 1, got %q", raw)
		}
		ssoStartPerMinute = n
	}

	cfg := &Config{
		Server: ServerConfig{
			DockerSocket: localDockerSocket(),
			Host:         host,
			Port:         port,
			AppURL:       strings.TrimRight(appURL, "/"),
			AppName:      appName,
			AgentImage:   agentImage,
			ReadTimeout:  15 * time.Second,
			WriteTimeout: 15 * time.Second,
		},
		Database: DatabaseConfig{
			Driver:          driver,
			DSN:             dsn,
			DataDir:         dataDir,
			DiskBudget:      diskBudget,
			MaxOpenConns:    getEnvInt("KY_DB_MAX_OPEN_CONNS", 25),
			MaxIdleConns:    getEnvInt("KY_DB_MAX_IDLE_CONNS", 5),
			ConnMaxLifetime: 15 * time.Minute,
		},
		Security: SecurityConfig{
			SessionSecret:  hex.EncodeToString(sessionKey),
			InstanceKey:    instanceKey,
			EncryptionKey:  encryptionKey,
			CookieSecure:   secure,
			CookieDomain:   getEnv("KY_COOKIE_DOMAIN", ""),
			SessionTTL:     7 * 24 * time.Hour,
			TrustedProxies: trustedProxies,

			SSOStartPerMinute: ssoStartPerMinute,
		},
		SSO: SSOConfig{
			Enabled:             getEnvBool("KY_SSO_ENABLED", false),
			KySignOnIssuer:      getEnv("KY_KYSIGNON_ISSUER", ""),
			KySignOnClientID:    getEnv("KY_KYSIGNON_CLIENT_ID", ""),
			KySignOnSecret:      getEnv("KY_KYSIGNON_SECRET", ""),
			KySignOnHMACSecret:  kysignonHMAC,
			GenericOIDCIssuer:   getEnv("KY_OIDC_ISSUER", ""),
			GenericOIDCClientID: getEnv("KY_OIDC_CLIENT_ID", ""),
			GenericOIDCSecret:   getEnv("KY_OIDC_SECRET", ""),
			SAMLEntityID:        getEnv("KY_SAML_ENTITY_ID", ""),
			SAMLMetadataURL:     getEnv("KY_SAML_METADATA_URL", ""),
			AutoProvision:       getEnvBool("KY_SSO_AUTO_PROVISION", false),
		},
		SCIM: SCIMConfig{}, // Retained type for legacy adapters; no runtime SCIM service.
		Backup: BackupConfig{
			Dir:                  getEnv("KY_BACKUP_DIR", ""),
			Keep:                 backupKeep,
			DepositInterval:      depositInterval,
			AllowPrivateRecovery: getEnvBool("KY_BACKUP_ALLOW_PRIVATE_RECOVERY", false),
		},
		Registry:  RegistryConfig{AllowPrivate: getEnvBool("KY_REGISTRY_ALLOW_PRIVATE", false)},
		Container: ContainerConfig{AllowPrivileged: getEnvBool("KY_CONTAINER_ALLOW_PRIVILEGED", false)},
		Captcha:   CaptchaConfig{Provider: captchaProvider, DifficultyPoW: powDifficulty},
		Suite:     SuiteConfig{RunnerSocket: runnerSocket},
	}

	return cfg, nil
}

func getEnv(key, defaultVal string) string {
	if val, ok := os.LookupEnv(key); ok && strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	return defaultVal
}

func getEnvInt(key string, defaultVal int) int {
	if val, ok := os.LookupEnv(key); ok {
		if intVal, err := strconv.Atoi(strings.TrimSpace(val)); err == nil {
			return intVal
		}
	}
	return defaultVal
}

func getEnvBool(key string, defaultVal bool) bool {
	if val, ok := os.LookupEnv(key); ok {
		lower := strings.ToLower(strings.TrimSpace(val))
		return lower == "true" || lower == "1" || lower == "yes" || lower == "on"
	}
	return defaultVal
}

// getEnvDuration parses a Go duration such as "24h" or "90m". Negative is refused; "0" disables.
func getEnvDuration(key string, defaultVal time.Duration) (time.Duration, error) {
	val, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(val) == "" {
		return defaultVal, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(val))
	if err != nil {
		return 0, err
	}
	if d < 0 {
		return 0, fmt.Errorf("%s is negative", val)
	}
	return d, nil
}

func generateRandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ParseTrustedProxies parses a comma-separated list of IPs and CIDR blocks into prefixes.
// A bare IP becomes a single-address prefix. An unparsable entry is a startup error: a
// silently dropped proxy would make the server ignore its X-Forwarded-For and lump every
// client behind it into one rate-limit bucket.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, field := range strings.Split(raw, ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		if strings.Contains(field, "/") {
			prefix, err := netip.ParsePrefix(field)
			if err != nil {
				return nil, fmt.Errorf("invalid CIDR %q: %w", field, err)
			}
			// Checked after unmapping: a mapped form like ::ffff:0.0.0.0/96 has Bits() == 96
			// here but means 0.0.0.0/0 once rewritten, and would otherwise slip the guard.
			masked := unmapPrefix(prefix).Masked()
			if masked.Bits() == 0 {
				return nil, fmt.Errorf("trusted proxy %q trusts every address; list the proxy's own address or subnet instead", field)
			}
			out = append(out, masked)
			continue
		}
		addr, err := netip.ParseAddr(field)
		if err != nil {
			return nil, fmt.Errorf("invalid IP %q: %w", field, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

// unmapPrefix rewrites an IPv4-mapped IPv6 prefix as the plain IPv4 one it means. Peers are
// unmapped before the allowlist is consulted, and netip.Prefix.Contains never matches across
// families, so a mapped entry would otherwise match nothing at all.
func unmapPrefix(p netip.Prefix) netip.Prefix {
	if !p.Addr().Is4In6() || p.Bits() < 96 {
		return p
	}
	return netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
}

// An explicitly empty value selects a control-plane-only installation.
func localDockerSocket() string {
	if path, ok := os.LookupEnv("KY_DOCKER_SOCKET"); ok {
		return path
	}
	return "/var/run/docker.sock"
}
