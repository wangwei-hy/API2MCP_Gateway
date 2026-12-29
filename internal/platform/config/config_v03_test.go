package config

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func masterKeyB64() string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x2a}, 32))
}

func hmacKeysJSON(secret []byte) string {
	doc := map[string]map[string]string{
		"admin-sign-1": {"key_type": KeyTypeHMACSecret, "material": base64.StdEncoding.EncodeToString(secret)},
	}
	data, _ := json.Marshal(doc)
	return string(data)
}

func rsaKeysJSON(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	doc := map[string]map[string]string{
		"client-rsa-1": {"key_type": KeyTypeRSAPublic, "material": base64.StdEncoding.EncodeToString(der)},
	}
	data, _ := json.Marshal(doc)
	return string(data)
}

// envForV03 sets a complete valid v0.3 environment and restores it on cleanup.
func envForV03(t *testing.T, overrides map[string]string) {
	t.Helper()
	values := map[string]string{
		EnvCredentialMasterKey: masterKeyB64(),
		EnvAdminJWTIssuer:      "api2mcp-admin",
		EnvAdminJWTAudience:    "api2mcp-admin-api",
		EnvAdminJWTAlgorithms:  "HS256",
		EnvAdminJWTSigningKID:  "admin-sign-1",
		EnvAdminJWTKeysJSON:    hmacKeysJSON(bytes.Repeat([]byte{0x11}, 32)),
		EnvClientJWTIssuer:     "api2mcp-client",
		EnvClientJWTAudience:   "api2mcp-mcp",
		EnvClientJWTAlgorithms: "RS256",
		EnvClientJWTKeysJSON:   rsaKeysJSON(t),
	}
	for k, v := range overrides {
		values[k] = v
	}
	for k := range values {
		old, ok := os.LookupEnv(k)
		t.Cleanup(func() {
			if !ok {
				_ = os.Unsetenv(k)
			} else {
				_ = os.Setenv(k, old)
			}
		})
		_ = os.Setenv(k, values[k])
	}
}

func TestV03Defaults(t *testing.T) {
	v := DefaultV03()
	if v.JWTLeewaySeconds != 30 || v.AdminJWTTTLSeconds != 3600 ||
		v.SessionAbsoluteSeconds != 28800 || v.SessionIdleSeconds != 1800 {
		t.Fatalf("JWT/session defaults drifted: %+v", v)
	}
	if v.Argon2MemoryKiB != 19456 || v.Argon2Iterations != 2 || v.Argon2Parallelism != 1 {
		t.Fatalf("Argon2 defaults drifted: %+v", v)
	}
	if v.DefaultRateLimitPerMinute != 120 || v.RateLimitWindowSeconds != 60 {
		t.Fatalf("rate-limit defaults drifted: %+v", v)
	}
	if v.LoginAccountFailThreshold != 5 || v.LoginIPFailThreshold != 20 || v.APIKeyFailThreshold != 20 {
		t.Fatalf("lockout defaults drifted: %+v", v)
	}
	if v.CSRFCookieName != "api2mcp_csrf" || v.CSRFHeaderName != "X-CSRF-Token" ||
		v.SessionCookieName != "api2mcp_session" {
		t.Fatalf("cookie defaults drifted: %+v", v)
	}
}

func TestV03LoadValid(t *testing.T) {
	envForV03(t, nil)
	v, err := LoadV03(context.Background(), "")
	if err != nil {
		t.Fatalf("LoadV03: %v", err)
	}
	if len(v.CredentialMasterKey) != 32 {
		t.Fatalf("master key length = %d", len(v.CredentialMasterKey))
	}
	if v.AdminJWT.SigningKID != "admin-sign-1" || v.AdminJWT.Keys["admin-sign-1"].KeyType != KeyTypeHMACSecret {
		t.Fatalf("admin JWT not loaded: %+v", v.AdminJWT)
	}
	if v.ClientJWT.Keys["client-rsa-1"].Public == nil {
		t.Fatalf("client RSA key not parsed: %+v", v.ClientJWT.Keys)
	}
}

func TestV03RejectMatrix(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]string
	}{
		{"missing master key", map[string]string{EnvCredentialMasterKey: ""}},
		{"master key wrong length", map[string]string{EnvCredentialMasterKey: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 31))}},
		{"master key not base64", map[string]string{EnvCredentialMasterKey: "not-base64!!"}},
		{"identical issuer", map[string]string{EnvClientJWTIssuer: "api2mcp-admin"}},
		{"empty audience", map[string]string{EnvAdminJWTAudience: ""}},
		{"admin public key", map[string]string{EnvAdminJWTKeysJSON: rsaKeysJSON(t)}},
		{"admin short secret", map[string]string{EnvAdminJWTKeysJSON: hmacKeysJSON(bytes.Repeat([]byte{1}, 31))}},
		{"client hmac key", map[string]string{EnvClientJWTKeysJSON: hmacKeysJSON(bytes.Repeat([]byte{2}, 32))}},
		{"admin alg es256", map[string]string{EnvAdminJWTAlgorithms: "ES256"}},
		{"client alg hs256", map[string]string{EnvClientJWTAlgorithms: "HS256"}},
		{"alg none", map[string]string{EnvAdminJWTAlgorithms: "HS256,none"}},
		{"signing kid missing", map[string]string{EnvAdminJWTSigningKID: "nope"}},
		{"signing kid empty", map[string]string{EnvAdminJWTSigningKID: ""}},
		{"leeway over 60", map[string]string{EnvJWTLeewaySeconds: "61"}},
		{"ttl over 3600", map[string]string{EnvAdminJWTTTLSeconds: "3601"}},
		{"argon2 below minimum", map[string]string{EnvArgon2MemoryKiB: "19455"}},
		{"argon2 iterations below", map[string]string{EnvArgon2Iterations: "1"}},
		{"argon2 parallelism zero", map[string]string{EnvArgon2Parallelism: "0"}},
		{"rate limit zero", map[string]string{EnvDefaultRateLimitPerMinute: "0"}},
		{"rate limit too high", map[string]string{EnvDefaultRateLimitPerMinute: "10001"}},
		{"rate window zero", map[string]string{EnvRateLimitWindowSeconds: "0"}},
		{"session idle zero", map[string]string{EnvSessionIdleSeconds: "0"}},
		{"bootstrap user without password", map[string]string{EnvBootstrapAdminUsername: "admin"}},
		{"duplicate fingerprint", map[string]string{
			EnvAdminJWTKeysJSON: `{"k1":{"key_type":"HMAC_SECRET","material":"` +
				base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32)) +
				`"},"k2":{"key_type":"HMAC_SECRET","material":"` +
				base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32)) + `"}}`,
			EnvAdminJWTSigningKID: "k1",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			envForV03(t, tc.overrides)
			if _, err := LoadV03(context.Background(), ""); err == nil {
				t.Fatal("expected INVALID_CONFIG rejection")
			} else if !IsInvalidConfig(err) {
				t.Fatalf("error is not INVALID_CONFIG: %v", err)
			}
		})
	}
}

func TestV03ErrorsNeverLeakMaterial(t *testing.T) {
	secret := bytes.Repeat([]byte{0x5a}, 32)
	envForV03(t, map[string]string{
		EnvAdminJWTKeysJSON:   hmacKeysJSON(secret),
		EnvAdminJWTSigningKID: "missing-kid",
	})
	_, err := LoadV03(context.Background(), "")
	if err == nil {
		t.Fatal("expected rejection")
	}
	encoded := base64.StdEncoding.EncodeToString(secret)
	msg := err.Error()
	if strings.Contains(msg, encoded) || strings.Contains(msg, string(secret)) {
		t.Fatalf("error leaked key material: %s", msg)
	}
}

func TestV03KeyOverlapRejected(t *testing.T) {
	// reuse the same RSA material for both configs is impossible (admin must
	// be HMAC), so overlap is tested via the same kid in both configs.
	kid := "shared-kid"
	envForV03(t, map[string]string{
		EnvAdminJWTSigningKID: kid,
		EnvAdminJWTKeysJSON: `{"` + kid + `":{"key_type":"HMAC_SECRET","material":"` +
			base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)) + `"}}`,
		EnvClientJWTKeysJSON: rsaKeysJSONWithKID(t, kid),
	})
	if _, err := LoadV03(context.Background(), ""); err == nil {
		t.Fatal("overlapping kid between admin and client must be rejected")
	}
}

func rsaKeysJSONWithKID(t *testing.T, kid string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	doc := map[string]map[string]string{
		kid: {"key_type": KeyTypeRSAPublic, "material": base64.StdEncoding.EncodeToString(der)},
	}
	data, _ := json.Marshal(doc)
	return string(data)
}

func TestNonLoopbackV03WarningText(t *testing.T) {
	c := Default()
	c.ListenAddress = "0.0.0.0:8080"
	if got := c.NonLoopbackWarning(); got != NonLoopbackAuthNoTLSWarningText {
		t.Fatalf("warning = %q, want %q", got, NonLoopbackAuthNoTLSWarningText)
	}
	if c.IsLoopbackListenAddress() {
		t.Fatal("0.0.0.0 must not be loopback")
	}
	c.ListenAddress = "127.0.0.1:8080"
	if got := c.NonLoopbackWarning(); got != "" {
		t.Fatalf("loopback warning = %q, want empty", got)
	}
	if !c.IsLoopbackListenAddress() {
		t.Fatal("127.0.0.1 must be loopback")
	}
}

func TestV03FileKeyPathRejected(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/config.yaml"
	if err := os.WriteFile(path, []byte("admin_jwt:\n  signing_kid: x\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	envForV03(t, nil)
	if _, err := LoadV03(context.Background(), path); err == nil {
		t.Fatal("file-based JWT key path must be rejected (frozen inline form)")
	}
}
