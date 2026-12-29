// v0.3 配置扩展：主密钥、引导管理员、静态 JWT、Argon2id 下限、登录/API Key
// 锁定阈值、默认限流、会话有效期与 CSRF/Cookie 名称（config-logging-v0.3.md
// §1/§1.1/§1.2、jwt-static-v0.3.md §2）。
//
// 加载与校验均为纯本地操作：不解析 DNS、不访问网络、不读取数据库。任何
// 敏感材料（主密钥、HMAC 密钥、口令）都不进入错误信息、日志或有效配置输出。

package config

import (
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// v0.3 配置默认值（config-logging-v0.3.md §1）。导出以便测试与调用方引用。
const (
	DefaultJWTLeewaySeconds       = 30
	DefaultAdminJWTTTLSeconds     = 3600
	DefaultSessionAbsoluteSeconds = 28800
	DefaultSessionIdleSeconds     = 1800

	DefaultArgon2MemoryKiB   = 19456 // 19 MiB (OWASP minimum, G-10)
	DefaultArgon2Iterations  = 2
	DefaultArgon2Parallelism = 1

	// Argon2id hard lower bounds. Higher values are allowed but must be
	// recorded by the operator because they affect login P95 (G-10).
	MinArgon2MemoryKiB   = 19456
	MinArgon2Iterations  = 2
	MinArgon2Parallelism = 1

	DefaultLoginAccountFailThreshold = 5
	DefaultLoginAccountWindowSeconds = 300
	DefaultLoginAccountLockSeconds   = 900

	DefaultLoginIPFailThreshold   = 20
	DefaultLoginIPWindowSeconds   = 300
	DefaultLoginIPBackoffSeconds  = 900
	DefaultAPIKeyFailThreshold    = 20
	DefaultAPIKeyFailWindowSecond = 300
	DefaultAPIKeyFailBackoffSecs  = 900

	DefaultRateLimitPerMinute  = 120
	DefaultRateLimitWindowSecs = 60
	MaxRateLimitPerMinute      = 10000
	MaxJWTLeewaySeconds        = 60
	MaxAdminJWTTTLSeconds      = 3600
	MinJWTSecretBytes          = 32

	DefaultCSRFCookieName    = "api2mcp_csrf"
	DefaultCSRFHeaderName    = "X-CSRF-Token"
	DefaultSessionCookieName = "api2mcp_session"
)

// 固定警示文案（config-logging-v0.3.md §1 表格），不受 log_level 过滤。
const (
	// NonLoopbackAuthNoTLSWarningText replaces the v0.2 "no auth" wording:
	// v0.3 has authentication but no TLS.
	NonLoopbackAuthNoTLSWarningText = "v0.3 已启用认证；未配置 TLS，不得暴露不可信网络"
	// MigrationDefaultPolicyWarningText marks a Tool whose policy is still the
	// v0.2 migration default and needs administrator review (FR-0307-10).
	MigrationDefaultPolicyWarningText = "v0.2 迁移默认策略需管理员复核"
)

// 固定警示标识（config-logging-v0.3.md §2 warning 字段）。
const (
	WarningNonLoopbackAuthNoTLS = "NON_LOOPBACK_AUTH_NO_TLS"
	WarningMigrationDefault     = "MIGRATION_DEFAULT_POLICY_REVIEW"
)

// JWT key types (jwt-static-v0.3.md §1.1/§2).
const (
	KeyTypeHMACSecret  = "HMAC_SECRET"
	KeyTypeRSAPublic   = "RSA_PUBLIC"
	KeyTypeECDSAPublic = "ECDSA_PUBLIC"
)

// JWT algorithm sets.
var (
	adminJWTAlgorithms  = []string{"HS256", "HS384", "HS512"}
	clientJWTAlgorithms = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512"}
)

// JWTKey is one loaded key with its SHA-256 fingerprint. Material is the raw
// key bytes (HMAC secret) or the decoded public key; it is never logged.
type JWTKey struct {
	KID         string
	KeyType     string
	Material    []byte
	Fingerprint string
	// Public is the parsed public key for RSA_PUBLIC / ECDSA_PUBLIC; nil for
	// HMAC_SECRET.
	Public any
}

// JWTConfig is one static verification configuration. Keys are provided in
// the frozen inline base64 raw-byte form (plan §2.2).
type JWTConfig struct {
	Issuer            string
	Audience          string
	AllowedAlgorithms []string
	LeewaySeconds     int
	TTLSeconds        int
	SigningKID        string
	Keys              map[string]JWTKey
}

// AdminJWTConfig and ClientJWTConfig are the two v0.3 static JWT configs.
type AdminJWTConfig = JWTConfig
type ClientJWTConfig = JWTConfig

// V03Config holds the v0.3 additions. It is loaded and validated together with
// the v0.2 Config; a nil V03Config means "v0.3 fields not loaded".
type V03Config struct {
	CredentialMasterKey    []byte
	BootstrapAdminUsername string
	BootstrapAdminPassword string

	AdminJWT  *JWTConfig
	ClientJWT *JWTConfig

	JWTLeewaySeconds       int
	AdminJWTTTLSeconds     int
	SessionAbsoluteSeconds int
	SessionIdleSeconds     int

	Argon2MemoryKiB   uint32
	Argon2Iterations  uint32
	Argon2Parallelism uint8

	LoginAccountFailThreshold int
	LoginAccountWindowSeconds int
	LoginAccountLockSeconds   int

	LoginIPFailThreshold  int
	LoginIPWindowSeconds  int
	LoginIPBackoffSeconds int

	APIKeyFailThreshold    int
	APIKeyFailWindowSecond int
	APIKeyFailBackoffSecs  int

	DefaultRateLimitPerMinute int
	RateLimitWindowSeconds    int

	CSRFCookieName    string
	CSRFHeaderName    string
	SessionCookieName string
}

// V03 env variable names (config-logging-v0.3.md §1.1).
const (
	EnvCredentialMasterKey       = "API2MCP_CREDENTIAL_MASTER_KEY"
	EnvBootstrapAdminUsername    = "API2MCP_BOOTSTRAP_ADMIN_USERNAME"
	EnvBootstrapAdminPassword    = "API2MCP_BOOTSTRAP_ADMIN_PASSWORD"
	EnvAdminJWTIssuer            = "API2MCP_ADMIN_JWT_ISSUER"
	EnvAdminJWTAudience          = "API2MCP_ADMIN_JWT_AUDIENCE"
	EnvAdminJWTAlgorithms        = "API2MCP_ADMIN_JWT_ALLOWED_ALGORITHMS"
	EnvAdminJWTSigningKID        = "API2MCP_ADMIN_JWT_SIGNING_KID"
	EnvAdminJWTKeysJSON          = "API2MCP_ADMIN_JWT_KEYS_JSON"
	EnvAdminJWTTTLSeconds        = "API2MCP_ADMIN_JWT_TTL_SECONDS"
	EnvAdminJWTLeewaySeconds     = "API2MCP_ADMIN_JWT_LEEWAY_SECONDS"
	EnvClientJWTIssuer           = "API2MCP_CLIENT_JWT_ISSUER"
	EnvClientJWTAudience         = "API2MCP_CLIENT_JWT_AUDIENCE"
	EnvClientJWTAlgorithms       = "API2MCP_CLIENT_JWT_ALLOWED_ALGORITHMS"
	EnvClientJWTKeysJSON         = "API2MCP_CLIENT_JWT_KEYS_JSON"
	EnvClientJWTLeewaySeconds    = "API2MCP_CLIENT_JWT_LEEWAY_SECONDS"
	EnvJWTLeewaySeconds          = "API2MCP_JWT_LEEWAY_SECONDS"
	EnvAdminJWTTTLSecondsAll     = "API2MCP_ADMIN_JWT_TTL_SECONDS"
	EnvSessionAbsoluteSeconds    = "API2MCP_SESSION_ABSOLUTE_SECONDS"
	EnvSessionIdleSeconds        = "API2MCP_SESSION_IDLE_SECONDS"
	EnvArgon2MemoryKiB           = "API2MCP_ARGON2_MEMORY_KIB"
	EnvArgon2Iterations          = "API2MCP_ARGON2_ITERATIONS"
	EnvArgon2Parallelism         = "API2MCP_ARGON2_PARALLELISM"
	EnvLoginAccountFailThreshold = "API2MCP_LOGIN_ACCOUNT_FAIL_THRESHOLD"
	EnvLoginAccountWindowSeconds = "API2MCP_LOGIN_ACCOUNT_WINDOW_SECONDS"
	EnvLoginAccountLockSeconds   = "API2MCP_LOGIN_ACCOUNT_LOCK_SECONDS"
	EnvLoginIPFailThreshold      = "API2MCP_LOGIN_IP_FAIL_THRESHOLD"
	EnvLoginIPWindowSeconds      = "API2MCP_LOGIN_IP_WINDOW_SECONDS"
	EnvLoginIPBackoffSeconds     = "API2MCP_LOGIN_IP_BACKOFF_SECONDS"
	EnvAPIKeyFailThreshold       = "API2MCP_APIKEY_FAIL_THRESHOLD"
	EnvAPIKeyFailWindowSeconds   = "API2MCP_APIKEY_FAIL_WINDOW_SECONDS"
	EnvAPIKeyFailBackoffSeconds  = "API2MCP_APIKEY_FAIL_BACKOFF_SECONDS"
	EnvDefaultRateLimitPerMinute = "API2MCP_DEFAULT_RATE_LIMIT_PER_MINUTE"
	EnvRateLimitWindowSeconds    = "API2MCP_RATE_LIMIT_WINDOW_SECONDS"
	EnvCSRFCookieName            = "API2MCP_CSRF_COOKIE_NAME"
	EnvCSRFHeaderName            = "API2MCP_CSRF_HEADER_NAME"
	EnvSessionCookieName         = "API2MCP_SESSION_COOKIE_NAME"
)

// V03 file keys.
const (
	fileKeyAdminJWT  = "admin_jwt"
	fileKeyClientJWT = "client_jwt"
)

// DefaultV03 returns the v0.3 defaults with no requirements satisfied (master
// key, JWT config and bootstrap admin are empty).
func DefaultV03() V03Config {
	return V03Config{
		JWTLeewaySeconds:          DefaultJWTLeewaySeconds,
		AdminJWTTTLSeconds:        DefaultAdminJWTTTLSeconds,
		SessionAbsoluteSeconds:    DefaultSessionAbsoluteSeconds,
		SessionIdleSeconds:        DefaultSessionIdleSeconds,
		Argon2MemoryKiB:           DefaultArgon2MemoryKiB,
		Argon2Iterations:          DefaultArgon2Iterations,
		Argon2Parallelism:         DefaultArgon2Parallelism,
		LoginAccountFailThreshold: DefaultLoginAccountFailThreshold,
		LoginAccountWindowSeconds: DefaultLoginAccountWindowSeconds,
		LoginAccountLockSeconds:   DefaultLoginAccountLockSeconds,
		LoginIPFailThreshold:      DefaultLoginIPFailThreshold,
		LoginIPWindowSeconds:      DefaultLoginIPWindowSeconds,
		LoginIPBackoffSeconds:     DefaultLoginIPBackoffSeconds,
		APIKeyFailThreshold:       DefaultAPIKeyFailThreshold,
		APIKeyFailWindowSecond:    DefaultAPIKeyFailWindowSecond,
		APIKeyFailBackoffSecs:     DefaultAPIKeyFailBackoffSecs,
		DefaultRateLimitPerMinute: DefaultRateLimitPerMinute,
		RateLimitWindowSeconds:    DefaultRateLimitWindowSecs,
		CSRFCookieName:            DefaultCSRFCookieName,
		CSRFHeaderName:            DefaultCSRFHeaderName,
		SessionCookieName:         DefaultSessionCookieName,
	}
}

// applyV03Env applies the v0.3 env overrides onto v.
func applyV03Env(v *V03Config) error {
	if raw, ok := os.LookupEnv(EnvCredentialMasterKey); ok {
		key, err := decodeBase64Key(EnvCredentialMasterKey, raw)
		if err != nil {
			return err
		}
		v.CredentialMasterKey = key
	}
	if raw, ok := os.LookupEnv(EnvBootstrapAdminUsername); ok {
		v.BootstrapAdminUsername = raw
	}
	if raw, ok := os.LookupEnv(EnvBootstrapAdminPassword); ok {
		v.BootstrapAdminPassword = raw
	}
	if raw, ok := os.LookupEnv(EnvCSRFCookieName); ok {
		v.CSRFCookieName = raw
	}
	if raw, ok := os.LookupEnv(EnvCSRFHeaderName); ok {
		v.CSRFHeaderName = raw
	}
	if raw, ok := os.LookupEnv(EnvSessionCookieName); ok {
		v.SessionCookieName = raw
	}
	if raw, ok := os.LookupEnv(EnvJWTLeewaySeconds); ok {
		n, err := parseInt(EnvJWTLeewaySeconds, raw)
		if err != nil {
			return err
		}
		v.JWTLeewaySeconds = n
	}
	if raw, ok := os.LookupEnv(EnvAdminJWTTTLSeconds); ok && strings.TrimSpace(raw) != "" {
		n, err := parseInt(EnvAdminJWTTTLSeconds, raw)
		if err != nil {
			return err
		}
		v.AdminJWTTTLSeconds = n
	}
	if raw, ok := os.LookupEnv(EnvSessionAbsoluteSeconds); ok {
		n, err := parseInt(EnvSessionAbsoluteSeconds, raw)
		if err != nil {
			return err
		}
		v.SessionAbsoluteSeconds = n
	}
	if raw, ok := os.LookupEnv(EnvSessionIdleSeconds); ok {
		n, err := parseInt(EnvSessionIdleSeconds, raw)
		if err != nil {
			return err
		}
		v.SessionIdleSeconds = n
	}
	if raw, ok := os.LookupEnv(EnvArgon2MemoryKiB); ok {
		n, err := parseInt(EnvArgon2MemoryKiB, raw)
		if err != nil {
			return err
		}
		v.Argon2MemoryKiB = uint32(n)
	}
	if raw, ok := os.LookupEnv(EnvArgon2Iterations); ok {
		n, err := parseInt(EnvArgon2Iterations, raw)
		if err != nil {
			return err
		}
		v.Argon2Iterations = uint32(n)
	}
	if raw, ok := os.LookupEnv(EnvArgon2Parallelism); ok {
		n, err := parseInt(EnvArgon2Parallelism, raw)
		if err != nil {
			return err
		}
		v.Argon2Parallelism = uint8(n)
	}
	intOverrides := []struct {
		env string
		dst *int
	}{
		{EnvLoginAccountFailThreshold, &v.LoginAccountFailThreshold},
		{EnvLoginAccountWindowSeconds, &v.LoginAccountWindowSeconds},
		{EnvLoginAccountLockSeconds, &v.LoginAccountLockSeconds},
		{EnvLoginIPFailThreshold, &v.LoginIPFailThreshold},
		{EnvLoginIPWindowSeconds, &v.LoginIPWindowSeconds},
		{EnvLoginIPBackoffSeconds, &v.LoginIPBackoffSeconds},
		{EnvAPIKeyFailThreshold, &v.APIKeyFailThreshold},
		{EnvAPIKeyFailWindowSeconds, &v.APIKeyFailWindowSecond},
		{EnvAPIKeyFailBackoffSeconds, &v.APIKeyFailBackoffSecs},
		{EnvDefaultRateLimitPerMinute, &v.DefaultRateLimitPerMinute},
		{EnvRateLimitWindowSeconds, &v.RateLimitWindowSeconds},
	}
	for _, o := range intOverrides {
		raw, ok := os.LookupEnv(o.env)
		if !ok {
			continue
		}
		n, err := parseInt(o.env, raw)
		if err != nil {
			return err
		}
		*o.dst = n
	}

	adminJWT, adminSet, err := loadJWTFromEnv(EnvAdminJWTIssuer, EnvAdminJWTAudience,
		EnvAdminJWTAlgorithms, EnvAdminJWTSigningKID, EnvAdminJWTKeysJSON, EnvAdminJWTTTLSeconds, EnvAdminJWTLeewaySeconds, true)
	if err != nil {
		return err
	}
	if adminSet {
		v.AdminJWT = adminJWT
	}
	clientJWT, clientSet, err := loadJWTFromEnv(EnvClientJWTIssuer, EnvClientJWTAudience,
		EnvClientJWTAlgorithms, "", EnvClientJWTKeysJSON, "", EnvClientJWTLeewaySeconds, false)
	if err != nil {
		return err
	}
	if clientSet {
		v.ClientJWT = clientJWT
	}
	return nil
}

// loadJWTFromEnv builds a JWTConfig from env variables. admin selects the
// admin rules (HMAC only, signing_kid required).
func loadJWTFromEnv(issEnv, audEnv, algEnv, signKIDEnv, keysEnv, ttlEnv, leewayEnv string, admin bool) (*JWTConfig, bool, error) {
	keysRaw, ok := os.LookupEnv(keysEnv)
	if !ok || strings.TrimSpace(keysRaw) == "" {
		// No key material: the config is not "set" through env.
		if _, hasIss := os.LookupEnv(issEnv); !hasIss {
			return nil, false, nil
		}
		return nil, false, newFieldError(strings.ToLower(keysEnv), "JWT keys must be provided when the JWT issuer is set")
	}
	cfg := &JWTConfig{
		Issuer:   os.Getenv(issEnv),
		Audience: os.Getenv(audEnv),
		Keys:     map[string]JWTKey{},
	}
	if raw, ok := os.LookupEnv(algEnv); ok && strings.TrimSpace(raw) != "" {
		cfg.AllowedAlgorithms = splitCommaList(raw)
	} else if admin {
		cfg.AllowedAlgorithms = []string{"HS256"}
	} else {
		cfg.AllowedAlgorithms = []string{"RS256"}
	}
	cfg.LeewaySeconds = DefaultJWTLeewaySeconds
	cfg.TTLSeconds = DefaultAdminJWTTTLSeconds
	if admin {
		cfg.SigningKID = os.Getenv(signKIDEnv)
		cfg.TTLSeconds = DefaultAdminJWTTTLSeconds
		if raw, ok := os.LookupEnv(ttlEnv); ok && strings.TrimSpace(raw) != "" {
			n, err := parseInt(ttlEnv, raw)
			if err != nil {
				return nil, false, err
			}
			cfg.TTLSeconds = n
		}
	}
	if raw, ok := os.LookupEnv(leewayEnv); ok && strings.TrimSpace(raw) != "" {
		n, err := parseInt(leewayEnv, raw)
		if err != nil {
			return nil, false, err
		}
		cfg.LeewaySeconds = n
	}
	keys, err := parseJWTKeysJSON(keysEnv, keysRaw)
	if err != nil {
		return nil, false, err
	}
	cfg.Keys = keys
	if err := finalizeJWTKeys(cfg, admin); err != nil {
		return nil, false, err
	}
	return cfg, true, nil
}

func splitCommaList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// jwtKeysJSON is the inline JSON shape: kid -> {key_type, material}.
type jwtKeysJSON map[string]struct {
	KeyType  string `json:"key_type"`
	Material string `json:"material"`
}

func parseJWTKeysJSON(field, raw string) (map[string]JWTKey, error) {
	var doc jwtKeysJSON
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		// Never echo the raw content: it may carry key material.
		return nil, newFieldError(field, "must be a JSON object of kid to {key_type, material}")
	}
	if len(doc) == 0 {
		return nil, newFieldError(field, "must declare at least one key")
	}
	out := make(map[string]JWTKey, len(doc))
	for kid, entry := range doc {
		key := JWTKey{KID: kid, KeyType: entry.KeyType}
		// Admin HMAC material is base64 raw bytes (not PEM). Client public
		// keys may be PEM or base64 DER (module-interfaces/jwt-static §5).
		raw := strings.TrimSpace(entry.Material)
		if entry.KeyType == KeyTypeHMACSecret {
			// Frozen loader form: HMAC material is base64 raw bytes, never PEM
			// (plan §2.2 / V3A2-13).
			if strings.Contains(raw, "-----BEGIN") {
				return nil, newFieldError(field, "HMAC_SECRET material must be base64 raw bytes, not PEM")
			}
			decoded, err := base64.StdEncoding.DecodeString(raw)
			if err != nil {
				return nil, newFieldError(field, "HMAC_SECRET material must be base64 raw bytes")
			}
			key.Material = decoded
		} else if strings.HasPrefix(raw, "-----BEGIN") {
			key.Material = []byte(raw)
		} else {
			decoded, err := base64.StdEncoding.DecodeString(raw)
			if err != nil {
				return nil, newFieldError(field, "key material must be base64 raw bytes or a PEM block")
			}
			key.Material = decoded
		}
		out[kid] = key
	}
	return out, nil
}

// finalizeJWTKeys validates key types against the admin/client rules and
// computes fingerprints / parses public keys.
func finalizeJWTKeys(cfg *JWTConfig, admin bool) error {
	field := fileKeyClientJWT
	envName := EnvClientJWTKeysJSON
	if admin {
		field = fileKeyAdminJWT
		envName = EnvAdminJWTKeysJSON
	}
	_ = field
	for kid, key := range cfg.Keys {
		if admin {
			if key.KeyType != KeyTypeHMACSecret {
				return newFieldError(envName, "admin_jwt keys must be HMAC_SECRET (V3A-01)")
			}
			if len(key.Material) < MinJWTSecretBytes {
				return newFieldError(envName, "HMAC secret for kid "+kid+" must be at least 32 bytes")
			}
		} else {
			switch key.KeyType {
			case KeyTypeRSAPublic:
				pub, err := decodeRSAPublicKey(key.Material)
				if err != nil {
					return newFieldError(envName, "RSA public key for kid "+kid+" is invalid")
				}
				key.Public = pub
			case KeyTypeECDSAPublic:
				pub, err := decodeECDSAPublicKey(key.Material)
				if err != nil {
					return newFieldError(envName, "ECDSA public key for kid "+kid+" is invalid")
				}
				key.Public = pub
			default:
				return newFieldError(envName, "client_jwt keys must be RSA_PUBLIC or ECDSA_PUBLIC")
			}
		}
		key.Fingerprint = jwkFingerprint(key.Material)
		cfg.Keys[kid] = key
	}
	if admin {
		for _, algo := range cfg.AllowedAlgorithms {
			if !contains(adminJWTAlgorithms, algo) {
				return newFieldError(EnvAdminJWTAlgorithms, "admin_jwt algorithms must be a subset of HS256/HS384/HS512")
			}
		}
		if cfg.SigningKID == "" {
			return newFieldError(EnvAdminJWTSigningKID, "signing_kid is required for admin_jwt")
		}
		if key, ok := cfg.Keys[cfg.SigningKID]; !ok || key.KeyType != KeyTypeHMACSecret {
			return newFieldError(EnvAdminJWTSigningKID, "signing_kid must reference an HMAC_SECRET key")
		}
	} else {
		for _, algo := range cfg.AllowedAlgorithms {
			if !contains(clientJWTAlgorithms, algo) {
				return newFieldError(EnvClientJWTAlgorithms, "client_jwt algorithms must be asymmetric (RS/PS/ES)")
			}
		}
	}
	return nil
}

func jwkFingerprint(material []byte) string {
	sum := sha256.Sum256(material)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func decodeRSAPublicKey(material []byte) (any, error) {
	if block, _ := pem.Decode(material); block != nil {
		material = block.Bytes
	}
	pub, err := x509.ParsePKIXPublicKey(material)
	if err != nil {
		return nil, err
	}
	if _, ok := pub.(*rsa.PublicKey); !ok {
		return nil, errors.New("not an RSA public key")
	}
	return pub, nil
}

func decodeECDSAPublicKey(material []byte) (any, error) {
	if block, _ := pem.Decode(material); block != nil {
		material = block.Bytes
	}
	pub, err := x509.ParsePKIXPublicKey(material)
	if err != nil {
		return nil, err
	}
	if _, ok := pub.(*ecdsa.PublicKey); !ok {
		return nil, errors.New("not an ECDSA public key")
	}
	return pub, nil
}

func decodeBase64Key(env, raw string) ([]byte, error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return nil, newFieldError(strings.ToLower(strings.TrimPrefix(env, EnvPrefix)), "must be base64-encoded 32 raw bytes")
	}
	if len(decoded) != 32 {
		return nil, newFieldError(strings.ToLower(strings.TrimPrefix(env, EnvPrefix)), "must decode to exactly 32 bytes")
	}
	return decoded, nil
}

// LoadV03 loads and validates the v0.3 configuration overlay: env variables
// take precedence over file values (plan §2.2: inline base64 raw bytes only).
// A file that contains admin_jwt/client_jwt is supported for parity with
// document/log contract, but the frozen loader form is inline base64 raw bytes,
// so file-based key paths are rejected.
func LoadV03(ctx context.Context, path string) (*V03Config, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	v := DefaultV03()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, newFieldErrorWithCause(fieldConfigFile, "cannot read configuration file", err)
		}
		if err := applyV03File(&v, data); err != nil {
			return nil, err
		}
	}
	if err := applyV03Env(&v); err != nil {
		return nil, err
	}
	if err := v.Validate(); err != nil {
		return nil, err
	}
	return &v, nil
}

func applyV03File(v *V03Config, data []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return newFieldError(fieldConfigFile, "malformed YAML or JSON")
	}
	root := &doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i]
		value := root.Content[i+1]
		if key.Kind != yaml.ScalarNode {
			continue
		}
		switch key.Value {
		case "credential_master_key":
			var raw string
			if value.Tag == "!!str" {
				_ = value.Decode(&raw)
			}
			if raw != "" {
				key, err := decodeBase64Key(EnvCredentialMasterKey, raw)
				if err != nil {
					return err
				}
				v.CredentialMasterKey = key
			}
		case "bootstrap_admin_username":
			if value.Tag == "!!str" {
				_ = value.Decode(&v.BootstrapAdminUsername)
			}
		case "bootstrap_admin_password":
			if value.Tag == "!!str" {
				_ = value.Decode(&v.BootstrapAdminPassword)
			}
		case fileKeyAdminJWT, fileKeyClientJWT:
			// Plan §2.2 froze the inline base64 raw-byte loader form; a file
			// based key path is a CR-level change, so it is rejected here.
			return newFieldError(key.Value, "static JWT config must be injected via environment variables (inline base64 raw bytes); file key paths require a CR")
		}
	}
	return nil
}

// Validate applies the fail-closed v0.3 rules (jwt-static-v0.3.md §2,
// config-logging-v0.3.md §1).
func (v *V03Config) Validate(adminCountKnown ...int) error {
	if v == nil {
		return newFieldError(fieldConfigFile, "v0.3 configuration is nil")
	}
	if len(v.CredentialMasterKey) != 32 {
		return newFieldError("credential_master_key", "API2MCP_CREDENTIAL_MASTER_KEY is required: base64-encoded 32 bytes")
	}
	if err := v.validateBootstrapAdmin(); err != nil {
		return err
	}
	if v.AdminJWT == nil || v.ClientJWT == nil {
		return newFieldError("admin_jwt", "admin_jwt and client_jwt static config are required")
	}
	if v.AdminJWT.Issuer == v.ClientJWT.Issuer || v.AdminJWT.Issuer == "" || v.ClientJWT.Issuer == "" {
		return newFieldError("admin_jwt", "admin_jwt.issuer and client_jwt.issuer must be non-empty and distinct")
	}
	if v.AdminJWT.Audience == "" || v.ClientJWT.Audience == "" {
		return newFieldError("admin_jwt", "audience must be non-empty for admin_jwt and client_jwt")
	}
	if err := validateJWTKIDOverlap(v); err != nil {
		return err
	}
	if err := validateJWTKeyFingerprintOverlap(v); err != nil {
		return err
	}
	if v.JWTLeewaySeconds > MaxJWTLeewaySeconds || v.JWTLeewaySeconds < 0 {
		return newFieldError("jwt_leeway_seconds", "must be between 0 and 60")
	}
	if v.AdminJWTTTLSeconds > MaxAdminJWTTTLSeconds || v.AdminJWTTTLSeconds <= 0 {
		return newFieldError("admin_jwt_ttl_seconds", "must be greater than 0 and at most 3600")
	}
	for _, cfg := range []*JWTConfig{v.AdminJWT, v.ClientJWT} {
		for _, algo := range cfg.AllowedAlgorithms {
			if strings.EqualFold(algo, "none") {
				return newFieldError("admin_jwt", "alg=none must never be allowed")
			}
		}
		if contains(cfg.AllowedAlgorithms, "none") || len(cfg.AllowedAlgorithms) == 0 {
			return newFieldError("admin_jwt", "allowed_algorithms must be a non-empty subset")
		}
	}
	if v.SessionAbsoluteSeconds <= 0 || v.SessionIdleSeconds <= 0 {
		return newFieldError("session_absolute_seconds", "must be greater than zero")
	}
	if v.Argon2MemoryKiB < MinArgon2MemoryKiB || v.Argon2Iterations < MinArgon2Iterations || v.Argon2Parallelism < MinArgon2Parallelism {
		return newFieldError("argon2_memory_kib", "Argon2id parameters must be at least 19456 KiB / 2 iterations / 1 parallelism")
	}
	positive := []struct {
		field string
		v     int
	}{
		{"login_account_fail_threshold", v.LoginAccountFailThreshold},
		{"login_account_window_seconds", v.LoginAccountWindowSeconds},
		{"login_account_lock_seconds", v.LoginAccountLockSeconds},
		{"login_ip_fail_threshold", v.LoginIPFailThreshold},
		{"login_ip_window_seconds", v.LoginIPWindowSeconds},
		{"login_ip_backoff_seconds", v.LoginIPBackoffSeconds},
		{"apikey_fail_threshold", v.APIKeyFailThreshold},
		{"apikey_fail_window_seconds", v.APIKeyFailWindowSecond},
		{"apikey_fail_backoff_seconds", v.APIKeyFailBackoffSecs},
	}
	for _, f := range positive {
		if f.v <= 0 {
			return newFieldError(f.field, "must be greater than zero")
		}
	}
	if v.DefaultRateLimitPerMinute <= 0 || v.DefaultRateLimitPerMinute > MaxRateLimitPerMinute {
		return newFieldError("default_rate_limit_per_minute", "must be greater than 0 and at most 10000")
	}
	if v.RateLimitWindowSeconds <= 0 {
		return newFieldError("rate_limit_window_seconds", "must be greater than zero")
	}
	if v.CSRFCookieName == "" || v.CSRFHeaderName == "" || v.SessionCookieName == "" {
		return newFieldError("csrf_cookie_name", "cookie and header names must not be empty")
	}
	return nil
}

func (v *V03Config) validateBootstrapAdmin() error {
	hasUser := strings.TrimSpace(v.BootstrapAdminUsername) != ""
	hasPass := strings.TrimSpace(v.BootstrapAdminPassword) != ""
	if hasUser != hasPass {
		return newFieldError("bootstrap_admin_username", "bootstrap username and password must be provided together")
	}
	return nil
}

func validateJWTKIDOverlap(v *V03Config) error {
	for kid := range v.ClientJWT.Keys {
		if _, ok := v.AdminJWT.Keys[kid]; ok {
			return newFieldError("client_jwt", "client_jwt kid must not overlap admin_jwt kid")
		}
	}
	return nil
}

func validateJWTKeyFingerprintOverlap(v *V03Config) error {
	seen := map[string]string{}
	for kid, key := range v.AdminJWT.Keys {
		if prev, ok := seen[key.Fingerprint]; ok && prev != kid {
			return newFieldError("admin_jwt", "duplicate key fingerprint across kids")
		}
		seen[key.Fingerprint] = kid
	}
	for _, key := range v.ClientJWT.Keys {
		if _, ok := seen[key.Fingerprint]; ok {
			return newFieldError("client_jwt", "client_jwt key material must not overlap admin_jwt")
		}
	}
	return nil
}
