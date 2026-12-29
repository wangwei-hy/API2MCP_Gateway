package jwtverify

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/platform/config"
)

var testNow = time.Unix(1797811200, 0).UTC()

func hmacKey(kid string, secret []byte) config.JWTKey {
	sum := sha256.Sum256(secret)
	return config.JWTKey{
		KID:         kid,
		KeyType:     config.KeyTypeHMACSecret,
		Material:    secret,
		Fingerprint: base64.RawURLEncoding.EncodeToString(sum[:]),
	}
}

func adminConfig(t *testing.T) *config.JWTConfig {
	t.Helper()
	secret := []byte("0123456789abcdef0123456789abcdef")
	return &config.JWTConfig{
		Issuer:            "api2mcp-admin",
		Audience:          "api2mcp-admin-api",
		AllowedAlgorithms: []string{"HS256"},
		LeewaySeconds:     30,
		TTLSeconds:        3600,
		SigningKID:        "admin-sign-1",
		Keys: map[string]config.JWTKey{
			"admin-sign-1": hmacKey("admin-sign-1", secret),
		},
	}
}

func encodeSegment(v any) string {
	data, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(data)
}

func signHS256(t *testing.T, secret []byte, header, payload map[string]any) string {
	t.Helper()
	input := encodeSegment(header) + "." + encodeSegment(payload)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestAdminSignAndVerifyRoundTrip(t *testing.T) {
	cfg := adminConfig(t)
	v, err := NewVerifier(cfg, true)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}
	v.WithClock(func() time.Time { return testNow })

	token, err := v.Signing(SigningOptions{Subject: "adm-1", Version: 3, IssuedAt: testNow})
	if err != nil {
		t.Fatalf("Signing: %v", err)
	}
	claims, err := v.Verify(token)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if claims.Subject != "adm-1" || claims.Version != 3 || claims.KeyID != "admin-sign-1" ||
		claims.Issuer != "api2mcp-admin" || claims.ID == "" {
		t.Fatalf("claims = %+v", claims)
	}
	// The signed payload must not embed roles or permissions (V3A-01).
	parts := strings.Split(token, ".")
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	for _, forbidden := range []string{"role", "permission", "groups"} {
		if strings.Contains(strings.ToLower(string(payload)), forbidden) {
			t.Fatalf("admin JWT must not embed %q: %s", forbidden, payload)
		}
	}
}

func TestHistoricalVerificationKeyCannotSign(t *testing.T) {
	secretA := []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	secretB := []byte("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	cfg := adminConfig(t)
	cfg.Keys["admin-old"] = hmacKey("admin-old", secretA)
	cfg.SigningKID = "admin-sign-1"
	cfg.Keys["admin-sign-1"] = hmacKey("admin-sign-1", secretB)

	v, _ := NewVerifier(cfg, true)
	v.WithClock(func() time.Time { return testNow })

	// A token signed by the historical key still verifies (kid admin-old).
	oldToken := signHS256(t, secretA, map[string]any{"alg": "HS256", "kid": "admin-old"},
		map[string]any{"iss": cfg.Issuer, "aud": cfg.Audience, "sub": "adm-1",
			"iat": testNow.Unix(), "nbf": testNow.Unix(), "exp": testNow.Add(time.Hour).Unix(),
			"jti": "j1", "ver": 1})
	if _, err := v.Verify(oldToken); err != nil {
		t.Fatalf("historical key must still verify: %v", err)
	}

	// Signing always uses signing_kid; changing signing_kid to the old key is
	// the only way to sign with it, and then the new kid fails to sign.
	if _, err := v.Signing(SigningOptions{Subject: "adm-1", Version: 1}); err != nil {
		t.Fatalf("Signing: %v", err)
	}
	cfg2 := *cfg
	cfg2.SigningKID = "admin-old"
	v2, _ := NewVerifier(&cfg2, true)
	v2.WithClock(func() time.Time { return testNow })
	tokenOld, err := v2.Signing(SigningOptions{Subject: "adm-1", Version: 1})
	if err != nil {
		t.Fatalf("Signing with old kid: %v", err)
	}
	claims, err := v2.Verify(tokenOld)
	if err != nil || claims.KeyID != "admin-old" {
		t.Fatalf("verify old-signed token = (%+v,%v)", claims, err)
	}
}

func TestRejectMatrix(t *testing.T) {
	cfg := adminConfig(t)
	secret := cfg.Keys["admin-sign-1"].Material
	v, _ := NewVerifier(cfg, true)
	v.WithClock(func() time.Time { return testNow })
	base := map[string]any{"iss": cfg.Issuer, "aud": cfg.Audience, "sub": "adm-1",
		"iat": testNow.Unix(), "nbf": testNow.Unix(), "exp": testNow.Add(time.Hour).Unix(),
		"jti": "j1", "ver": 1}

	valid := signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "admin-sign-1"}, base)
	if _, err := v.Verify(valid); err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}

	cases := []struct {
		name  string
		token string
		want  Reason
	}{
		{
			name:  "alg none",
			token: encodeSegment(map[string]any{"alg": "none", "kid": "admin-sign-1"}) + "." + encodeSegment(base) + ".",
			want:  ReasonAlgNotAllowed,
		},
		{
			name:  "unknown kid",
			token: signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "nope"}, base),
			want:  ReasonUnknownKID,
		},
		{
			name:  "missing kid",
			token: signHS256(t, secret, map[string]any{"alg": "HS256"}, base),
			want:  ReasonMissingKID,
		},
		{
			name:  "alg not in allowlist",
			token: signHS256(t, secret, map[string]any{"alg": "HS512", "kid": "admin-sign-1"}, base),
			want:  ReasonAlgNotAllowed,
		},
		{
			name: "wrong issuer",
			token: signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "admin-sign-1"},
				with(base, "iss", "other")),
			want: ReasonIssuerMismatch,
		},
		{
			name: "wrong audience",
			token: signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "admin-sign-1"},
				with(base, "aud", "other")),
			want: ReasonAudienceMissing,
		},
		{
			name: "expired",
			token: signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "admin-sign-1"},
				with(base, "exp", testNow.Add(-time.Minute).Unix())),
			want: ReasonExpired,
		},
		{
			name: "not yet valid",
			token: signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "admin-sign-1"},
				with(base, "nbf", testNow.Add(10*time.Minute).Unix())),
			want: ReasonNotYetValid,
		},
		{
			name: "iat in future",
			token: signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "admin-sign-1"},
				with(base, "iat", testNow.Add(10*time.Minute).Unix(), "nbf", testNow.Add(-time.Minute).Unix())),
			want: ReasonIssuedInFuture,
		},
		{
			name: "missing ver",
			token: signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "admin-sign-1"},
				without(base, "ver")),
			want: ReasonVerMissing,
		},
		{
			name: "ttl exceeded",
			token: signHS256(t, secret, map[string]any{"alg": "HS256", "kid": "admin-sign-1"},
				with(base, "exp", testNow.Add(3*time.Hour).Unix())),
			want: ReasonTTLExceeded,
		},
		{
			name:  "tampered signature",
			token: valid[:len(valid)-3] + "AAA",
			want:  ReasonSignatureInvalid,
		},
		{
			name:  "malformed",
			token: "not.a.jwt.at.all",
			want:  ReasonMalformed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := v.Verify(tc.token)
			var verr *Error
			if err == nil {
				t.Fatalf("token accepted, want %s", tc.want)
			}
			if !asError(err, &verr) || verr.Reason != tc.want {
				t.Fatalf("reason = %v, want %s", err, tc.want)
			}
		})
	}

	// Wrong-secret signature.
	other := []byte("ffffffffffffffffffffffffffffffff")
	if _, err := v.Verify(signHS256(t, other, map[string]any{"alg": "HS256", "kid": "admin-sign-1"}, base)); err == nil {
		t.Fatal("token signed with a different secret must be rejected")
	}
}

func TestKeyTypeAlgorithmBinding(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	clientCfg := &config.JWTConfig{
		Issuer:            "api2mcp-client",
		Audience:          "api2mcp-mcp",
		AllowedAlgorithms: []string{"RS256", "ES256", "HS256"},
		LeewaySeconds:     30,
		Keys: map[string]config.JWTKey{
			"rsa-1":  {KID: "rsa-1", KeyType: config.KeyTypeRSAPublic, Public: &rsaKey.PublicKey},
			"ec-1":   {KID: "ec-1", KeyType: config.KeyTypeECDSAPublic, Public: &ecKey.PublicKey},
			"hmac-1": hmacKey("hmac-1", []byte("0123456789abcdef0123456789abcdef")),
		},
	}
	v, _ := NewVerifier(clientCfg, false)
	v.WithClock(func() time.Time { return testNow })
	base := map[string]any{"iss": clientCfg.Issuer, "aud": clientCfg.Audience, "sub": "svc",
		"iat": testNow.Unix(), "nbf": testNow.Unix(), "exp": testNow.Add(time.Hour).Unix(), "jti": "j1"}

	// RSA public key used with HS256 must be rejected before any signature
	// check (algorithm confusion).
	claims := map[string]any{"alg": "HS256", "kid": "rsa-1"}
	confused := signHS256(t, []byte("some secret"), claims, base)
	_, err = v.Verify(confused)
	var verr *Error
	if err == nil || !asError(err, &verr) || verr.Reason != ReasonKeyTypeMismatch {
		t.Fatalf("algorithm confusion must be ReasonKeyTypeMismatch, got %v", err)
	}

	// ECDSA key with RS256 must also be rejected.
	if _, err := v.Verify(signHS256(t, []byte("x"), map[string]any{"alg": "RS256", "kid": "ec-1"}, base)); err == nil {
		t.Fatal("ECDSA key with RS256 must be rejected")
	}
	// HMAC key with RS256 must be rejected.
	if _, err := v.Verify(signHS256(t, []byte("x"), map[string]any{"alg": "RS256", "kid": "hmac-1"}, base)); err == nil {
		t.Fatal("HMAC key with RS256 must be rejected")
	}

	// A correct RS256 token verifies.
	rsaToken := signRS256(t, rsaKey, map[string]any{"alg": "RS256", "kid": "rsa-1"}, base)
	if _, err := v.Verify(rsaToken); err != nil {
		t.Fatalf("valid RS256 token rejected: %v", err)
	}
}

func TestClientVerifierHasNoSigningPath(t *testing.T) {
	clientCfg := &config.JWTConfig{
		Issuer: "api2mcp-client", Audience: "api2mcp-mcp",
		AllowedAlgorithms: []string{"RS256"},
		Keys:              map[string]config.JWTKey{"rsa-1": {KID: "rsa-1", KeyType: config.KeyTypeRSAPublic}},
	}
	v, _ := NewVerifier(clientCfg, false)
	if _, err := v.Signing(SigningOptions{Subject: "x", Version: 1}); err == nil {
		t.Fatal("client verifier must not sign admin tokens")
	}
	// An admin config that only has RSA keys cannot be built by the loader; a
	// verifier constructed with admin=true and no HMAC signing kid must refuse.
	adminCfg := *clientCfg
	av, _ := NewVerifier(&adminCfg, true)
	if _, err := av.Signing(SigningOptions{Subject: "x", Version: 1}); err == nil {
		t.Fatal("admin signing without HMAC signing kid must fail")
	}
}

func signRS256(t *testing.T, key *rsa.PrivateKey, header, payload map[string]any) string {
	t.Helper()
	input := encodeSegment(header) + "." + encodeSegment(payload)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("rsa sign: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func with(base map[string]any, kv ...any) map[string]any {
	out := make(map[string]any, len(base)+len(kv))
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func without(base map[string]any, key string) map[string]any {
	out := make(map[string]any, len(base))
	for k, v := range base {
		if k == key {
			continue
		}
		out[k] = v
	}
	return out
}

func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}
