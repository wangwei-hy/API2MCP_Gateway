// Package jwtverify 实现 v0.3 的静态 JWT 验签与管理员签发
// （jwt-static-v0.3.md §1-§3、REQ-0301 FR-0301-7/13、REQ-0302 FR-0302-4/6/10/11）。
//
// 规则冻结：
//   - kid 必填且必须存在于该配置的 keys 映射；缺失/未知一律拒绝；
//   - alg 必须在该配置的 allowed_algorithms 内（alg=none 永不接受）；
//   - 密钥类型与算法强绑定：HMAC_SECRET 仅 HS*、RSA_PUBLIC 仅 RS*/PS*、
//     ECDSA_PUBLIC 仅 ES*；
//   - 校验 iss（严格等于）、aud（包含）、exp/nbf/iat（含 leeway）；
//   - 管理员 JWT 只由 signing_kid 对应的 HMAC_SECRET 签发，claims 含
//     jti 与 ver，且**不嵌入角色或权限**；
//   - v0.3 不支持数据库配置、JWKS URL、discovery URL 或自动密钥轮换。
//
// 本包不记录、不回显原始 token、密钥或 claim 内容；错误只以 reason_code 表达。
package jwtverify

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/platform/config"
)

// Reason is the internal reason code attached to a verification failure
// (logged, never returned to unchanged clients).
type Reason string

// Internal failure reasons. They never carry token or key material.
const (
	ReasonMalformed        Reason = "JWT_MALFORMED"
	ReasonUnknownKID       Reason = "JWT_UNKNOWN_KID"
	ReasonMissingKID       Reason = "JWT_MISSING_KID"
	ReasonAlgNotAllowed    Reason = "JWT_ALG_NOT_ALLOWED"
	ReasonKeyTypeMismatch  Reason = "JWT_KEY_TYPE_MISMATCH"
	ReasonIssuerMismatch   Reason = "JWT_ISSUER_MISMATCH"
	ReasonAudienceMissing  Reason = "JWT_AUDIENCE_MISSING"
	ReasonExpired          Reason = "JWT_EXPIRED"
	ReasonNotYetValid      Reason = "JWT_NOT_YET_VALID"
	ReasonIssuedInFuture   Reason = "JWT_IAT_IN_FUTURE"
	ReasonSignatureInvalid Reason = "JWT_SIGNATURE_INVALID"
	ReasonVerMissing       Reason = "JWT_VER_MISSING"
	ReasonTTLExceeded      Reason = "JWT_TTL_EXCEEDED"
	ReasonKeyUnavailable   Reason = "JWT_KEY_UNAVAILABLE"
)

// Error is a verification failure carrying only a reason code.
type Error struct {
	Reason Reason
}

func (e *Error) Error() string {
	return "jwtverify: " + string(e.Reason)
}

// ErrNotSigningKey is returned when Signing attempts a key that is not the
// configured signing kid.
var ErrNotSigningKey = errors.New("jwtverify: not the configured signing key")

// Claims is the verified claim set handed to callers. It carries only what
// authorization needs; no role/permission is embedded (V3A-01).
type Claims struct {
	Issuer    string
	Audience  []string
	Subject   string
	KeyID     string
	Version   int64
	ID        string
	IssuedAt  time.Time
	NotBefore time.Time
	ExpiresAt time.Time
}

// Verifier verifies tokens against one static config.
type Verifier struct {
	cfg   *config.JWTConfig
	admin bool
	nowFn func() time.Time
}

// NewVerifier builds a verifier for a static config. admin selects the admin
// rules (ver claim required, HMAC only) versus client rules.
func NewVerifier(cfg *config.JWTConfig, admin bool) (*Verifier, error) {
	if cfg == nil || len(cfg.Keys) == 0 {
		return nil, errors.New("jwtverify: static JWT config with at least one key is required")
	}
	return &Verifier{cfg: cfg, admin: admin, nowFn: func() time.Time { return time.Now().UTC() }}, nil
}

// WithClock injects a deterministic clock (G-08). A nil clock keeps UTC now.
func (v *Verifier) WithClock(now func() time.Time) *Verifier {
	if v == nil {
		return v
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	v.nowFn = now
	return v
}

type header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ,omitempty"`
}

type rawClaims struct {
	Issuer    string          `json:"iss"`
	Audience  json.RawMessage `json:"aud"`
	Subject   string          `json:"sub"`
	IssuedAt  *json.Number    `json:"iat"`
	NotBefore *json.Number    `json:"nbf"`
	ExpiresAt *json.Number    `json:"exp"`
	ID        string          `json:"jti"`
	Version   *json.Number    `json:"ver"`
}

// Verify checks the signature and registered claims, returning the verified
// claim set or a *Error carrying a reason code.
func (v *Verifier) Verify(rawToken string) (Claims, error) {
	if v == nil || v.cfg == nil {
		return Claims{}, &Error{Reason: ReasonKeyUnavailable}
	}
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return Claims{}, &Error{Reason: ReasonMalformed}
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, &Error{Reason: ReasonMalformed}
	}
	var h header
	if err := json.Unmarshal(headerJSON, &h); err != nil {
		return Claims{}, &Error{Reason: ReasonMalformed}
	}
	if h.Kid == "" {
		return Claims{}, &Error{Reason: ReasonMissingKID}
	}
	key, ok := v.cfg.Keys[h.Kid]
	if !ok {
		return Claims{}, &Error{Reason: ReasonUnknownKID}
	}
	if !contains(v.cfg.AllowedAlgorithms, h.Alg) || strings.EqualFold(h.Alg, "none") {
		return Claims{}, &Error{Reason: ReasonAlgNotAllowed}
	}
	if !keyTypeMatchesAlgorithm(key.KeyType, h.Alg) {
		return Claims{}, &Error{Reason: ReasonKeyTypeMismatch}
	}
	signingInput := parts[0] + "." + parts[1]
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, &Error{Reason: ReasonMalformed}
	}
	if err := verifySignature(key, h.Alg, []byte(signingInput), signature); err != nil {
		return Claims{}, &Error{Reason: ReasonSignatureInvalid}
	}

	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, &Error{Reason: ReasonMalformed}
	}
	dec := json.NewDecoder(strings.NewReader(string(payloadJSON)))
	dec.UseNumber()
	var rc rawClaims
	if err := dec.Decode(&rc); err != nil {
		return Claims{}, &Error{Reason: ReasonMalformed}
	}
	if rc.Issuer != v.cfg.Issuer {
		return Claims{}, &Error{Reason: ReasonIssuerMismatch}
	}
	aud, err := parseAudience(rc.Audience)
	if err != nil {
		return Claims{}, &Error{Reason: ReasonMalformed}
	}
	if !contains(aud, v.cfg.Audience) {
		return Claims{}, &Error{Reason: ReasonAudienceMissing}
	}
	now := v.nowFn()
	leeway := time.Duration(v.cfg.LeewaySeconds) * time.Second
	if rc.ExpiresAt != nil {
		exp, err := rc.ExpiresAt.Int64()
		if err != nil {
			return Claims{}, &Error{Reason: ReasonMalformed}
		}
		if now.After(time.Unix(exp, 0).Add(leeway)) {
			return Claims{}, &Error{Reason: ReasonExpired}
		}
	}
	if rc.NotBefore != nil {
		nbf, err := rc.NotBefore.Int64()
		if err != nil {
			return Claims{}, &Error{Reason: ReasonMalformed}
		}
		if now.Before(time.Unix(nbf, 0).Add(-leeway)) {
			return Claims{}, &Error{Reason: ReasonNotYetValid}
		}
	}
	if rc.IssuedAt != nil {
		iat, err := rc.IssuedAt.Int64()
		if err != nil {
			return Claims{}, &Error{Reason: ReasonMalformed}
		}
		if iat > now.Add(leeway).Unix() {
			return Claims{}, &Error{Reason: ReasonIssuedInFuture}
		}
		if rc.ExpiresAt != nil {
			exp, _ := rc.ExpiresAt.Int64()
			if exp-iat > int64(v.cfg.TTLSeconds) && v.cfg.TTLSeconds > 0 {
				return Claims{}, &Error{Reason: ReasonTTLExceeded}
			}
		}
	}

	claims := Claims{
		Issuer:   rc.Issuer,
		Audience: aud,
		Subject:  rc.Subject,
		KeyID:    h.Kid,
		ID:       rc.ID,
	}
	if rc.IssuedAt != nil {
		iat, _ := rc.IssuedAt.Int64()
		claims.IssuedAt = time.Unix(iat, 0).UTC()
	}
	if rc.NotBefore != nil {
		nbf, _ := rc.NotBefore.Int64()
		claims.NotBefore = time.Unix(nbf, 0).UTC()
	}
	if rc.ExpiresAt != nil {
		exp, _ := rc.ExpiresAt.Int64()
		claims.ExpiresAt = time.Unix(exp, 0).UTC()
	}
	if v.admin {
		if rc.Version == nil {
			return Claims{}, &Error{Reason: ReasonVerMissing}
		}
		ver, err := rc.Version.Int64()
		if err != nil || ver < 1 {
			return Claims{}, &Error{Reason: ReasonVerMissing}
		}
		claims.Version = ver
	}
	return claims, nil
}

// SigningOptions describes one administrator JWT to sign.
type SigningOptions struct {
	Subject   string
	Version   int64
	IssuedAt  time.Time
	ExpiresAt time.Time
	// ID is the jti; it is generated when empty.
	ID string
}

// Signing signs an administrator JWT with the configured signing kid. Only the
// signing kid's key may sign; historical verification keys cannot.
func (v *Verifier) Signing(opts SigningOptions) (string, error) {
	if !v.admin || v.cfg == nil {
		return "", ErrNotSigningKey
	}
	key, ok := v.cfg.Keys[v.cfg.SigningKID]
	if !ok || key.KeyType != config.KeyTypeHMACSecret {
		return "", ErrNotSigningKey
	}
	alg := "HS256"
	if len(v.cfg.AllowedAlgorithms) > 0 {
		alg = v.cfg.AllowedAlgorithms[0]
	}
	if !contains(v.cfg.AllowedAlgorithms, alg) {
		return "", ErrNotSigningKey
	}
	issuedAt := opts.IssuedAt
	if issuedAt.IsZero() {
		issuedAt = v.nowFn()
	}
	expiresAt := opts.ExpiresAt
	if expiresAt.IsZero() {
		expiresAt = issuedAt.Add(time.Duration(v.cfg.TTLSeconds) * time.Second)
	}
	id := opts.ID
	if id == "" {
		generated, err := randomJTI()
		if err != nil {
			return "", err
		}
		id = generated
	}
	audience := v.cfg.Audience
	h := header{Alg: alg, Kid: v.cfg.SigningKID, Typ: "JWT"}
	payload := map[string]any{
		"iss": v.cfg.Issuer,
		"aud": audience,
		"sub": opts.Subject,
		"iat": issuedAt.Unix(),
		"nbf": issuedAt.Unix(),
		"exp": expiresAt.Unix(),
		"jti": id,
		"ver": opts.Version,
	}
	headerJSON, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(payloadJSON)
	signature, err := signHMAC(key.Material, alg, []byte(signingInput))
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func keyTypeMatchesAlgorithm(keyType, alg string) bool {
	switch keyType {
	case config.KeyTypeHMACSecret:
		return strings.HasPrefix(alg, "HS")
	case config.KeyTypeRSAPublic:
		return strings.HasPrefix(alg, "RS") || strings.HasPrefix(alg, "PS")
	case config.KeyTypeECDSAPublic:
		return strings.HasPrefix(alg, "ES")
	default:
		return false
	}
}

func hashForAlgorithm(alg string) crypto.Hash {
	switch alg {
	case "HS256", "RS256", "PS256", "ES256":
		return crypto.SHA256
	case "HS384", "RS384", "PS384", "ES384":
		return crypto.SHA384
	default:
		return crypto.SHA512
	}
}

func signHMAC(secret []byte, alg string, input []byte) ([]byte, error) {
	var mac hashWriter
	switch alg {
	case "HS256":
		mac = hmac.New(sha256.New, secret)
	case "HS384":
		mac = hmac.New(sha512.New384, secret)
	case "HS512":
		mac = hmac.New(sha512.New, secret)
	default:
		return nil, ErrNotSigningKey
	}
	_, _ = mac.Write(input)
	return mac.Sum(nil), nil
}

func verifySignature(key config.JWTKey, alg string, input, signature []byte) error {
	switch alg {
	case "HS256", "HS384", "HS512":
		want, err := signHMAC(key.Material, alg, input)
		if err != nil {
			return err
		}
		if !hmac.Equal(want, signature) {
			return errors.New("signature mismatch")
		}
		return nil
	case "RS256", "RS384", "RS512":
		pub, ok := key.Public.(*rsa.PublicKey)
		if !ok {
			return errors.New("key is not RSA public")
		}
		digest := digestOf(alg, input)
		return rsa.VerifyPKCS1v15(pub, hashForAlgorithm(alg), digest, signature)
	case "PS256", "PS384", "PS512":
		pub, ok := key.Public.(*rsa.PublicKey)
		if !ok {
			return errors.New("key is not RSA public")
		}
		digest := digestOf(alg, input)
		return rsa.VerifyPSS(pub, hashForAlgorithm(alg), digest, signature, nil)
	case "ES256", "ES384", "ES512":
		pub, ok := key.Public.(*ecdsa.PublicKey)
		if !ok {
			return errors.New("key is not ECDSA public")
		}
		digest := digestOf(alg, input)
		size := (pub.Curve.Params().BitSize + 7) / 8
		if len(signature) != 2*size {
			return errors.New("signature size mismatch")
		}
		r := newBigInt(signature[:size])
		s := newBigInt(signature[size:])
		if !ecdsa.Verify(pub, digest, r, s) {
			return errors.New("signature mismatch")
		}
		return nil
	default:
		return errors.New("unsupported algorithm")
	}
}

func digestOf(alg string, input []byte) []byte {
	switch hashForAlgorithm(alg) {
	case crypto.SHA256:
		sum := sha256.Sum256(input)
		return sum[:]
	case crypto.SHA384:
		sum := sha512.Sum384(input)
		return sum[:]
	default:
		sum := sha512.Sum512(input)
		return sum[:]
	}
}

// hashWriter is the minimal subset of hash.Hash used for HMAC.
type hashWriter interface {
	Write([]byte) (int, error)
	Sum([]byte) []byte
}

func parseAudience(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return []string{single}, nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil, err
	}
	return many, nil
}

func contains(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}

func randomJTI() (string, error) {
	buf := make([]byte, 16)
	if _, err := cryptoRandRead(buf); err != nil {
		return "", fmt.Errorf("jwtverify: jti generation failed: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
