package jwtverify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"testing"

	"github.com/api2mcp/gateway/internal/platform/config"
)

// TestKeyLoaderForms pins the frozen loader form (plan §2.2): admin HMAC
// material is base64 raw bytes (not PEM); client public keys may be PEM or
// base64 DER. This test exercises config.LoadV03 through the public API only.
func TestKeyLoaderForms(t *testing.T) {
	secret := bytes.Repeat([]byte{0x41}, 32)
	adminJSON := `{"admin-sign-1":{"key_type":"HMAC_SECRET","material":"` +
		base64.StdEncoding.EncodeToString(secret) + `"}}`

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	if err != nil {
		t.Fatalf("MarshalPKIXPublicKey: %v", err)
	}
	clientDERJSON := `{"client-rsa-1":{"key_type":"RSA_PUBLIC","material":"` +
		base64.StdEncoding.EncodeToString(der) + `"}}`
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	clientPEMJSON := `{"client-rsa-1":{"key_type":"RSA_PUBLIC","material":` + jsonString(string(pemBytes)) + `}}`

	_ = sha256.Sum256(nil)

	cases := []struct {
		name    string
		env     map[string]string
		wantErr bool
	}{
		{
			name: "admin base64 raw bytes and client DER",
			env: map[string]string{
				"MASTER":      base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)),
				"ADMIN_KEYS":  adminJSON,
				"CLIENT_KEYS": clientDERJSON,
			},
		},
		{
			name: "client PEM form",
			env: map[string]string{
				"MASTER":      base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)),
				"ADMIN_KEYS":  adminJSON,
				"CLIENT_KEYS": clientPEMJSON,
			},
		},
		{
			name: "admin PEM material rejected (frozen raw-bytes form)",
			env: map[string]string{
				"MASTER":      base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)),
				"ADMIN_KEYS":  `{"admin-sign-1":{"key_type":"HMAC_SECRET","material":"-----BEGIN SECRET-----\nQQ==\n-----END SECRET-----"}}`,
				"CLIENT_KEYS": clientDERJSON,
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restore := applyEnv(tc.env)
			defer restore()
			_, err := loadV03()
			if tc.wantErr && err == nil {
				t.Fatal("expected loader rejection")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("loader rejected valid form: %v", err)
			}
		})
	}
}

func jsonString(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

func applyEnv(values map[string]string) func() {
	names := []string{
		"API2MCP_CREDENTIAL_MASTER_KEY",
		"API2MCP_ADMIN_JWT_ISSUER",
		"API2MCP_ADMIN_JWT_AUDIENCE",
		"API2MCP_ADMIN_JWT_ALLOWED_ALGORITHMS",
		"API2MCP_ADMIN_JWT_SIGNING_KID",
		"API2MCP_ADMIN_JWT_KEYS_JSON",
		"API2MCP_CLIENT_JWT_ISSUER",
		"API2MCP_CLIENT_JWT_AUDIENCE",
		"API2MCP_CLIENT_JWT_ALLOWED_ALGORITHMS",
		"API2MCP_CLIENT_JWT_KEYS_JSON",
		"API2MCP_BOOTSTRAP_ADMIN_USERNAME",
		"API2MCP_BOOTSTRAP_ADMIN_PASSWORD",
	}
	prev := map[string]string{}
	for _, n := range names {
		prev[n] = os.Getenv(n)
		_ = os.Unsetenv(n)
	}
	_ = os.Setenv("API2MCP_CREDENTIAL_MASTER_KEY", values["MASTER"])
	_ = os.Setenv("API2MCP_ADMIN_JWT_ISSUER", "api2mcp-admin")
	_ = os.Setenv("API2MCP_ADMIN_JWT_AUDIENCE", "api2mcp-admin-api")
	_ = os.Setenv("API2MCP_ADMIN_JWT_ALLOWED_ALGORITHMS", "HS256")
	_ = os.Setenv("API2MCP_ADMIN_JWT_SIGNING_KID", "admin-sign-1")
	_ = os.Setenv("API2MCP_ADMIN_JWT_KEYS_JSON", values["ADMIN_KEYS"])
	_ = os.Setenv("API2MCP_CLIENT_JWT_ISSUER", "api2mcp-client")
	_ = os.Setenv("API2MCP_CLIENT_JWT_AUDIENCE", "api2mcp-mcp")
	_ = os.Setenv("API2MCP_CLIENT_JWT_ALLOWED_ALGORITHMS", "RS256")
	_ = os.Setenv("API2MCP_CLIENT_JWT_KEYS_JSON", values["CLIENT_KEYS"])
	return func() {
		for _, n := range names {
			if prev[n] == "" {
				_ = os.Unsetenv(n)
			} else {
				_ = os.Setenv(n, prev[n])
			}
		}
	}
}

func loadV03() (any, error) {
	return config.LoadV03(context.Background(), "")
}
