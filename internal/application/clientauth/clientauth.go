// Package clientauth 实现 MCP Client 认证：API Key 生命周期、静态 Client JWT
// 验签与 (iss, sub) → client_id 预置映射，以及认证失败限速
// （REQ-0302、DD-v0.3.md §3.2、jwt-static-v0.3.md §3/§4、T-V03-10）。
//
// 冻结语义：
//   - API Key：≥32 字节随机、带展示前缀；明文仅在创建/轮换响应返回一次；仅存
//     SHA-256、前缀与末四位；过期/禁用/轮换立即失效，无自动宽限期；
//     X-API-Key 认证，恒定时间比较；
//   - Client JWT：kid/算法/密钥类型/iss/aud/exp/nbf 全部校验，拒绝 alg=none 与
//     跨面签名；
//   - (iss, sub) 必须命中预置映射；未映射以 JWT_MAPPING_MISSING 拒绝，**不**自动
//     登记 Client；
//   - 认证失败统一 401 AUTH_INVALID_CREDENTIAL；超限写 AUTHRATE_LIMITED 审计并
//     与 Tool 限流完全独立；
//   - 认证成功后角色、策略、限流、审计一律使用 client_id 作为 actor_id。
//
// 本包只依赖 internal/domain、internal/application/ports 与标准库。

package clientauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Errors returned by the use case.
var (
	// ErrNilRepositories reports an incomplete repository bundle.
	ErrNilRepositories = errors.New("clientauth: repositories are required")
	// ErrNilJWTVerifier reports a missing client JWT verifier.
	ErrNilJWTVerifier = errors.New("clientauth: client JWT verifier is required")
	// ErrNilLimiter reports a missing failure limiter.
	ErrNilLimiter = errors.New("clientauth: failure limiter is required")
)

// KeyFormat is the frozen API Key layout: "v03key" + base62(length) segments.
const (
	// KeyPrefixDisplayLen is the number of leading characters shown as prefix.
	KeyPrefixDisplayLen = 8
	// KeyLast4Len is the number of trailing characters shown as last4.
	KeyLast4Len = 4
	// KeySecretBytes is the random entropy of one API Key (32 bytes = 256 bit).
	KeySecretBytes = 32
)

// JWTVerifier verifies one client JWT. platform/jwtverify implements the logic;
// the composition root adapts it here.
type JWTVerifier interface {
	Verify(ctx context.Context, rawToken string) (ports.TokenClaims, error)
}

// Options configures the use case.
type Options struct {
	Repository ports.Repositories
	JWT        JWTVerifier
	Limiter    FailureLimiter
	Audit      ports.AuditWriter
	Clock      ports.Clock
	// FailWindow / FailBackoff configure the (source_ip, key_prefix) mechanism.
	FailThreshold int
	FailWindow    time.Duration
	FailBackoff   time.Duration
}

// FailureLimiter is the auth-failure throttle keyed by (source_ip, key_prefix).
// It is intentionally distinct from the Tool rate limiter.
type FailureLimiter interface {
	Allow(ctx context.Context, sourceIP, keyPrefix string) (bool, time.Duration, error)
	RecordFailure(ctx context.Context, sourceIP, keyPrefix string) error
	Reset(ctx context.Context, sourceIP, keyPrefix string) error
}

// UseCase implements client authentication and API Key lifecycle.
type UseCase struct {
	repos   ports.Repositories
	jwt     JWTVerifier
	limiter FailureLimiter
	audit   ports.AuditWriter
	clock   ports.Clock
	opt     Options
}

// New validates options and builds the use case.
func New(opts Options) (*UseCase, error) {
	if opts.Repository.Clients == nil || opts.Repository.ClientAPIKeys == nil ||
		opts.Repository.ClientJWTIdentityMaps == nil {
		return nil, ErrNilRepositories
	}
	if opts.JWT == nil {
		return nil, ErrNilJWTVerifier
	}
	if opts.Limiter == nil {
		return nil, ErrNilLimiter
	}
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	if opts.FailThreshold <= 0 {
		opts.FailThreshold = 20
	}
	if opts.FailWindow <= 0 {
		opts.FailWindow = 5 * time.Minute
	}
	if opts.FailBackoff <= 0 {
		opts.FailBackoff = 15 * time.Minute
	}
	return &UseCase{repos: opts.Repository, jwt: opts.JWT, limiter: opts.Limiter, audit: opts.Audit, clock: opts.Clock, opt: opts}, nil
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// Identity is the authenticated runtime subject.
type Identity struct {
	ClientID string
	Roles    []string
}

// RequestCredentials carries the raw credentials of one MCP request.
type RequestCredentials struct {
	APIKey        string
	BearerToken   string
	SourceIP      string
	UserAgent     string
	CorrelationID string
}

// Authenticate resolves the caller from an X-API-Key or a Bearer Client JWT.
//
// Both supplied -> AUTH_AMBIGUOUS_CREDENTIAL; neither -> AUTH_REQUIRED.
func (u *UseCase) Authenticate(ctx context.Context, cred RequestCredentials) (*Identity, error) {
	if cred.APIKey != "" && cred.BearerToken != "" {
		return nil, ambiguousError()
	}
	switch {
	case cred.APIKey != "":
		return u.authenticateAPIKey(ctx, cred)
	case cred.BearerToken != "":
		return u.authenticateJWT(ctx, cred)
	default:
		return nil, authRequiredError()
	}
}

func (u *UseCase) authenticateAPIKey(ctx context.Context, cred RequestCredentials) (*Identity, error) {
	prefix := displayPrefix(cred.APIKey)
	allowed, retryAfter, err := u.limiter.Allow(ctx, cred.SourceIP, prefix)
	if err != nil {
		return nil, u.internal(ctx, cred, "limiter failure")
	}
	if !allowed {
		u.auditAuthn(ctx, cred, "", "client.authn.failure", "AUTHRATE_LIMITED")
		return nil, throttleError(retryAfter)
	}
	hash := hashKey(cred.APIKey)
	row, lookupErr := u.repos.ClientAPIKeys.GetByKeyHash(ctx, hash)
	now := u.clock.Now().UTC()
	if lookupErr != nil || row == nil {
		// Either the key does not exist or the hash differs. Treat both as an
		// ordinary failure without revealing which.
		u.failAPIKey(ctx, cred, prefix, "")
		return nil, invalidCredentialError()
	}
	if !constantTimeEqual(row.KeyHash, hash) ||
		row.Status != domain.ClientApiKeyStatusActive ||
		(row.ExpiresAt != nil && !now.Before(*row.ExpiresAt)) {
		reason := "AUTH_INVALID_CREDENTIAL"
		switch {
		case row.Status != domain.ClientApiKeyStatusActive:
			reason = "APIKEY_DISABLED"
		case row.ExpiresAt != nil && !now.Before(*row.ExpiresAt):
			reason = "APIKEY_EXPIRED"
		}
		u.failAPIKey(ctx, cred, prefix, row.ClientID)
		u.auditAuthn(ctx, cred, row.ClientID, "client.authn.failure", reason)
		return nil, invalidCredentialError()
	}
	// Confirm the owning Client is still active.
	client, err := u.repos.Clients.Get(ctx, row.ClientID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			u.failAPIKey(ctx, cred, prefix, row.ClientID)
			return nil, invalidCredentialError()
		}
		return nil, err
	}
	if client.Status != "active" {
		u.failAPIKey(ctx, cred, prefix, row.ClientID)
		u.auditAuthn(ctx, cred, row.ClientID, "client.authn.failure", "CLIENT_DISABLED")
		return nil, invalidCredentialError()
	}
	_ = u.limiter.Reset(ctx, cred.SourceIP, prefix)
	roles, err := u.repos.Clients.RolesForClient(ctx, row.ClientID)
	if err != nil {
		return nil, err
	}
	u.auditAuthn(ctx, cred, row.ClientID, "client.authn.success", "")
	return &Identity{ClientID: row.ClientID, Roles: roles}, nil
}

func (u *UseCase) failAPIKey(ctx context.Context, cred RequestCredentials, prefix, clientID string) {
	_ = u.limiter.RecordFailure(ctx, cred.SourceIP, prefix)
	u.auditAction(ctx, cred, "apikey.authn.failure", clientID, "AUTH_INVALID_CREDENTIAL")
}

func (u *UseCase) authenticateJWT(ctx context.Context, cred RequestCredentials) (*Identity, error) {
	allowed, retryAfter, err := u.limiter.Allow(ctx, cred.SourceIP, "")
	if err != nil {
		return nil, u.internal(ctx, cred, "limiter failure")
	}
	if !allowed {
		u.auditAuthn(ctx, cred, "", "client.authn.failure", "AUTHRATE_LIMITED")
		return nil, throttleError(retryAfter)
	}
	claims, verifyErr := u.jwt.Verify(ctx, cred.BearerToken)
	if verifyErr != nil {
		_ = u.limiter.RecordFailure(ctx, cred.SourceIP, "")
		u.auditAuthn(ctx, cred, "", "client.authn.failure", "JWT_INVALID")
		return nil, invalidCredentialError()
	}
	mapping, mapErr := u.repos.ClientJWTIdentityMaps.GetBySubject(ctx, claims.Issuer, claims.Subject)
	if mapErr != nil {
		if domain.HasCode(mapErr, domain.CodeNotFound) {
			_ = u.limiter.RecordFailure(ctx, cred.SourceIP, "")
			u.auditAuthn(ctx, cred, "", "client.authn.failure", "JWT_MAPPING_MISSING")
			return nil, invalidCredentialError()
		}
		return nil, mapErr
	}
	client, err := u.repos.Clients.Get(ctx, mapping.ClientID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			_ = u.limiter.RecordFailure(ctx, cred.SourceIP, "")
			u.auditAuthn(ctx, cred, "", "client.authn.failure", "JWT_MAPPING_MISSING")
			return nil, invalidCredentialError()
		}
		return nil, err
	}
	if client.Status != "active" {
		_ = u.limiter.RecordFailure(ctx, cred.SourceIP, "")
		u.auditAuthn(ctx, cred, mapping.ClientID, "client.authn.failure", "CLIENT_DISABLED")
		return nil, invalidCredentialError()
	}
	_ = u.limiter.Reset(ctx, cred.SourceIP, "")
	roles, err := u.repos.Clients.RolesForClient(ctx, mapping.ClientID)
	if err != nil {
		return nil, err
	}
	u.auditAuthn(ctx, cred, mapping.ClientID, "client.authn.success", "")
	return &Identity{ClientID: mapping.ClientID, Roles: roles}, nil
}

// CreateAPIKeyInput describes one API Key creation.
type CreateAPIKeyInput struct {
	ClientID      string
	Name          string
	ExpiresAt     *time.Time
	SourceIP      string
	CorrelationID string
}

// APIKeySecret is the one-time plaintext returned by Create/Rotate.
type APIKeySecret struct {
	ID        string
	ClientID  string
	Name      string
	APIKey    string // plaintext, returned exactly once
	Prefix    string
	Last4     string
	Rotation  int
	ExpiresAt *time.Time
}

// CreateAPIKey issues a new API Key. The plaintext is returned once and never
// persisted, logged or audited.
func (u *UseCase) CreateAPIKey(ctx context.Context, in CreateAPIKeyInput) (*APIKeySecret, error) {
	if strings.TrimSpace(in.Name) == "" {
		return nil, invalidArgumentsError("api key name is required")
	}
	plaintext, prefix, last4, err := newAPIKey()
	if err != nil {
		return nil, err
	}
	now := u.clock.Now().UTC()
	key := &domain.ClientApiKey{
		ID:        newRowID(),
		ClientID:  in.ClientID,
		Name:      in.Name,
		Prefix:    prefix,
		Last4:     last4,
		KeyHash:   hashKey(plaintext),
		Status:    domain.ClientApiKeyStatusActive,
		ExpiresAt: in.ExpiresAt,
		Rotation:  1,
	}
	if err := u.repos.ClientAPIKeys.Create(ctx, key); err != nil {
		return nil, err
	}
	u.auditAction(ctx, RequestCredentials{SourceIP: in.SourceIP, CorrelationID: in.CorrelationID},
		"apikey.created", in.ClientID, "")
	_ = now
	return &APIKeySecret{ID: key.ID, ClientID: key.ClientID, Name: key.Name, APIKey: plaintext,
		Prefix: prefix, Last4: last4, Rotation: key.Rotation, ExpiresAt: key.ExpiresAt}, nil
}

// RotateAPIKey issues a new secret and increments the rotation counter. The old
// secret stops working immediately (no grace period).
func (u *UseCase) RotateAPIKey(ctx context.Context, id, sourceIP, correlationID string) (*APIKeySecret, error) {
	key, err := u.repos.ClientAPIKeys.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	plaintext, prefix, last4, err := newAPIKey()
	if err != nil {
		return nil, err
	}
	key.Prefix = prefix
	key.Last4 = last4
	key.KeyHash = hashKey(plaintext)
	key.Rotation++
	key.Status = domain.ClientApiKeyStatusActive
	if err := u.repos.ClientAPIKeys.UpdateKeyMaterial(ctx, key); err != nil {
		return nil, err
	}
	u.auditAction(ctx, RequestCredentials{SourceIP: sourceIP, CorrelationID: correlationID}, "apikey.rotated", key.ClientID, "")
	return &APIKeySecret{ID: key.ID, ClientID: key.ClientID, Name: key.Name, APIKey: plaintext,
		Prefix: prefix, Last4: last4, Rotation: key.Rotation, ExpiresAt: key.ExpiresAt}, nil
}

// SetAPIKeyStatus enables or disables an API Key.
func (u *UseCase) SetAPIKeyStatus(ctx context.Context, id string, enable bool, sourceIP, correlationID string) error {
	key, err := u.repos.ClientAPIKeys.Get(ctx, id)
	if err != nil {
		return err
	}
	if enable {
		key.Status = domain.ClientApiKeyStatusActive
	} else {
		key.Status = domain.ClientApiKeyStatusDisabled
	}
	if err := u.repos.ClientAPIKeys.UpdateStatus(ctx, key); err != nil {
		return err
	}
	action := "apikey.disabled"
	if enable {
		action = "apikey.enabled"
	}
	u.auditAction(ctx, RequestCredentials{SourceIP: sourceIP, CorrelationID: correlationID}, action, key.ClientID, "")
	return nil
}

// ---- errors ----

func invalidCredentialError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthentication, domain.CodeAuthInvalidCredential, "invalid credential")
}
func authRequiredError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthentication, domain.CodeAuthRequired, "authentication required")
}
func ambiguousError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthentication, domain.CodeAuthAmbiguousCredential, "multiple credentials supplied")
}
func invalidArgumentsError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, message)
}
func throttleError(retryAfter time.Duration) *domain.GatewayError {
	_ = retryAfter
	return invalidCredentialError()
}
func (u *UseCase) internal(ctx context.Context, cred RequestCredentials, msg string) error {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, msg)
}

// ---- audit ----

func (u *UseCase) auditAuthn(ctx context.Context, cred RequestCredentials, clientID, action, reason string) {
	details := map[string]any{}
	if reason != "" {
		details["reason_detail"] = reason
	}
	if clientID != "" {
		details["client_id"] = clientID
	}
	actorType := domain.AuditActorAnonymous
	actorID := ""
	if clientID != "" {
		actorType = domain.AuditActorClient
		actorID = clientID
	}
	u.writeAudit(ctx, actorType, actorID, action, domain.AuditResourceClient, clientID, reason, cred.SourceIP, cred.UserAgent, cred.CorrelationID, details)
}

func (u *UseCase) auditAction(ctx context.Context, cred RequestCredentials, action, clientID, reason string) {
	details := map[string]any{}
	if reason != "" {
		details["reason_detail"] = reason
	}
	if clientID != "" {
		details["client_id"] = clientID
	}
	u.writeAudit(ctx, domain.AuditActorSystem, "system", action, domain.AuditResourceAPIKey, clientID, reason, cred.SourceIP, cred.UserAgent, cred.CorrelationID, details)
}

func (u *UseCase) writeAudit(ctx context.Context, actorType domain.AuditActorType, actorID, action, resourceType, resourceID, reason, sourceIP, userAgent, correlationID string, details map[string]any) {
	if u.audit == nil {
		return
	}
	id, err := randomAuditID()
	if err != nil {
		return
	}
	outcome := domain.AuditOutcomeSuccess
	if strings.HasSuffix(action, ".failure") {
		outcome = domain.AuditOutcomeDenied
	}
	ev := domain.AuditEvent{
		AuditID:       id,
		OccurredAt:    u.clock.Now().UTC(),
		ActorType:     actorType,
		ActorID:       actorID,
		Action:        action,
		ResourceType:  resourceType,
		ResourceID:    resourceID,
		Outcome:       outcome,
		ReasonCode:    reason,
		SourceIP:      sourceIP,
		UserAgent:     domain.TruncateAuditUserAgent(userAgent),
		CorrelationID: correlationID,
		Details:       details,
	}
	_ = u.audit.WritePassive(ctx, &ev)
}

// ---- helpers ----

// newAPIKey returns (plaintext, prefix, last4). The plaintext form is
// "v03key_<base64url(32 bytes)>".
func newAPIKey() (plaintext, prefix, last4 string, err error) {
	buf := make([]byte, KeySecretBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", "", "", fmt.Errorf("clientauth: api key generation failed: %w", err)
	}
	plaintext = "v03key_" + base64.RawURLEncoding.EncodeToString(buf)
	prefix = plaintext[:KeyPrefixDisplayLen]
	last4 = plaintext[len(plaintext)-KeyLast4Len:]
	return plaintext, prefix, last4, nil
}

func displayPrefix(key string) string {
	if len(key) <= KeyPrefixDisplayLen {
		return key
	}
	return key[:KeyPrefixDisplayLen]
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func newRowID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "id-fallback"
	}
	return hex.EncodeToString(buf)
}

func randomAuditID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var diff byte
	for i := 0; i < len(a); i++ {
		diff |= a[i] ^ b[i]
	}
	return diff == 0
}
