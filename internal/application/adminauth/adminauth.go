// Package adminauth 实现管理员认证：本地登录、服务端会话、CSRF、管理员 JWT、
// 改密、退出与双机制登录限速（REQ-0301、REQ-0304 FR-0304-3/6、
// admin-api-v0.3.md §2、DD-v0.3.md §3.1、ADR-0019/0028、T-V03-08）。
//
// 冻结语义：
//   - 用户名精确字节匹配；Argon2id 恒定时间校验；失败统一 401
//     AUTH_INVALID_CREDENTIAL，不区分账号是否存在；
//   - 双机制限速（账号 5/5min → 锁 15min；IP 20/5min → 退避 15min），时间来自
//     注入的 Clock；
//   - 会话令牌 ≥128 bit 不透明，仅存 SHA-256；绝对 8h + 空闲 30min；
//   - CSRF 令牌与会话绑定，状态变更请求必须匹配（首登强制改密不豁免）；
//   - 管理员 JWT 由 signing_kid 的 HMAC 签发，含 jti/ver，不含任何角色；
//   - 每请求验签 + ver == AuthVersion + 实时 AdminUser 状态与 RoleBinding；
//   - 改密：ver++ 并失效该用户全部会话与既有 JWT，不重签、不返回会话；
//   - 退出只失效当前 Cookie 会话；Bearer 方式退出不产生任何吊销效果；
//   - 首登强制改密：除改密/退出外一律 403 PASSWORD_CHANGE_REQUIRED。
//
// 本包只依赖 internal/domain、internal/application/ports 与标准库。

package adminauth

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

// Errors returned by the use case. They never carry credentials.
var (
	// ErrNilRepositories reports an incomplete repository bundle.
	ErrNilRepositories = errors.New("adminauth: repositories are required")
	// ErrNilPasswordHasher reports a missing hasher.
	ErrNilPasswordHasher = errors.New("adminauth: password hasher is required")
	// ErrNilTokenSigner reports a missing admin JWT signer/verifier.
	ErrNilTokenSigner = errors.New("adminauth: admin token signer is required")
	// ErrNilLimiter reports a missing login rate limiter.
	ErrNilLimiter = errors.New("adminauth: login rate limiter is required")
	// ErrNilAudit reports a missing audit writer.
	ErrNilAudit = errors.New("adminauth: audit writer is required")
)

// TokenSigner signs and verifies administrator JWTs. It is implemented on top
// of platform/jwtverify so this package stays adapter-free.
type TokenSigner interface {
	// Sign issues one admin JWT for subject with auth version ver.
	Sign(ctx context.Context, subject string, ver int64) (SignedToken, error)
	// Verify validates a raw admin JWT and returns its verified claims.
	Verify(ctx context.Context, rawToken string) (ports.TokenClaims, error)
}

// SignedToken is one issued administrator JWT.
type SignedToken struct {
	Token     string
	ExpiresIn int
}

// Options configures the use case.
type Options struct {
	Repository     ports.Repositories
	PasswordHasher ports.PasswordHasher
	Signer         TokenSigner
	Limiter        ports.LoginRateLimiter
	Audit          ports.AuditWriter
	Clock          ports.Clock

	// AbsoluteTTL / IdleTTL bound a session (default 8h / 30m).
	AbsoluteTTL time.Duration
	IdleTTL     time.Duration
	// SessionCookieName / CSRFCookieName / CSRFHeaderName are the frozen names.
	SessionCookieName string
	CSRFCookieName    string
	CSRFHeaderName    string
	// Secure marks the cookies Secure (HTTPS deployments).
	Secure bool
	// AccountFailThreshold / AccountWindow / AccountLockSeconds configure the
	// account mechanism (5 / 5min / 15min defaults).
	AccountFailThreshold int
	AccountWindow        time.Duration
	AccountLock          time.Duration
	// IPFailThreshold / IPWindow / IPBackoff configure the IP mechanism
	// (20 / 5min / 15min defaults).
	IPFailThreshold int
	IPWindow        time.Duration
	IPBackoff       time.Duration
}

// UseCase implements administrator authentication.
type UseCase struct {
	repos   ports.Repositories
	hasher  ports.PasswordHasher
	signer  TokenSigner
	limiter ports.LoginRateLimiter
	audit   ports.AuditWriter
	clock   ports.Clock
	opt     Options
}

// New validates options and builds the use case.
func New(opts Options) (*UseCase, error) {
	if opts.Repository.AdminUsers == nil || opts.Repository.AdminSessions == nil ||
		opts.Repository.Roles == nil {
		return nil, ErrNilRepositories
	}
	if opts.PasswordHasher == nil {
		return nil, ErrNilPasswordHasher
	}
	if opts.Signer == nil {
		return nil, ErrNilTokenSigner
	}
	if opts.Limiter == nil {
		return nil, ErrNilLimiter
	}
	if opts.Audit == nil {
		return nil, ErrNilAudit
	}
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	if opts.AbsoluteTTL <= 0 {
		opts.AbsoluteTTL = 8 * time.Hour
	}
	if opts.IdleTTL <= 0 {
		opts.IdleTTL = 30 * time.Minute
	}
	if opts.SessionCookieName == "" {
		opts.SessionCookieName = "api2mcp_session"
	}
	if opts.CSRFCookieName == "" {
		opts.CSRFCookieName = "api2mcp_csrf"
	}
	if opts.CSRFHeaderName == "" {
		opts.CSRFHeaderName = "X-CSRF-Token"
	}
	if opts.AccountFailThreshold <= 0 {
		opts.AccountFailThreshold = 5
	}
	if opts.AccountWindow <= 0 {
		opts.AccountWindow = 5 * time.Minute
	}
	if opts.AccountLock <= 0 {
		opts.AccountLock = 15 * time.Minute
	}
	if opts.IPFailThreshold <= 0 {
		opts.IPFailThreshold = 20
	}
	if opts.IPWindow <= 0 {
		opts.IPWindow = 5 * time.Minute
	}
	if opts.IPBackoff <= 0 {
		opts.IPBackoff = 15 * time.Minute
	}
	return &UseCase{
		repos:   opts.Repository,
		hasher:  opts.PasswordHasher,
		signer:  opts.Signer,
		limiter: opts.Limiter,
		audit:   opts.Audit,
		clock:   opts.Clock,
		opt:     opts,
	}, nil
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// LoginInput is one login attempt.
type LoginInput struct {
	Username      string
	Password      string
	SourceIP      string
	UserAgent     string
	CorrelationID string
}

// SessionCookies describes the Set-Cookie values issued on login.
type SessionCookies struct {
	SessionCookie string
	CSRFCookie    string
	Secure        bool
}

// LoginResult is the login response payload (admin-api-v0.3.md §2.1).
type LoginResult struct {
	AdminUserID        string
	Username           string
	MustChangePassword bool
	CSRFToken          string
	AdminJWT           string
	ExpiresIn          int
	TokenType          string
	Cookies            SessionCookies
}

// Login authenticates an administrator and issues a session plus an admin JWT.
func (u *UseCase) Login(ctx context.Context, in LoginInput) (*LoginResult, error) {
	// 1. Dual-mechanism throttle (account 5/5min, IP 20/5min).
	allowed, retryAfter, err := u.limiter.Allow(ctx, in.Username, in.SourceIP)
	if err != nil {
		return nil, u.internal(ctx, in, "login limiter failure")
	}
	if !allowed {
		reason := ""
		if r, ok := u.limiter.(interface{ ReasonOf() string }); ok {
			reason = r.ReasonOf()
		}
		u.auditLocked(ctx, in, reason)
		return nil, throttleError(retryAfter)
	}

	// 2. Lookup by exact username and verify the Argon2id hash.
	user, lookupErr := u.repos.AdminUsers.GetByUsername(ctx, in.Username)
	verified := false
	if lookupErr == nil && user != nil && user.Status == domain.AdminUserStatusActive {
		ok, err := u.hasher.Verify(ctx, user.PasswordHash, in.Password)
		if err != nil {
			return nil, u.internal(ctx, in, "password verification failure")
		}
		verified = ok
	} else if lookupErr != nil && !domain.HasCode(lookupErr, domain.CodeNotFound) {
		return nil, u.internal(ctx, in, "user lookup failure")
	}
	if !verified {
		_ = u.limiter.RecordFailure(ctx, in.Username, in.SourceIP)
		u.auditLogin(ctx, in, "admin.login.failure", "BAD_CREDENTIAL")
		return nil, invalidCredentialError()
	}

	// 3. Reset counters and issue the session.
	_ = u.limiter.Reset(ctx, in.Username, in.SourceIP)
	now := u.clock.Now().UTC()
	sessionToken, csrfToken, err := u.createSession(ctx, *user, now)
	if err != nil {
		return nil, err
	}
	token, err := u.signer.Sign(ctx, user.ID, user.AuthVersion)
	if err != nil {
		return nil, u.internal(ctx, in, "admin token signing failure")
	}
	u.auditLogin(ctx, in, "admin.login.success", "")
	return &LoginResult{
		AdminUserID:        user.ID,
		Username:           user.Username,
		MustChangePassword: user.MustChangePassword,
		CSRFToken:          csrfToken,
		AdminJWT:           token.Token,
		ExpiresIn:          token.ExpiresIn,
		TokenType:          "Bearer",
		Cookies: SessionCookies{
			SessionCookie: u.opt.SessionCookieName + "=" + sessionToken,
			CSRFCookie:    u.opt.CSRFCookieName + "=" + csrfToken,
			Secure:        u.opt.Secure,
		},
	}, nil
}

func (u *UseCase) createSession(ctx context.Context, user domain.AdminUser, now time.Time) (sessionToken, csrfToken string, err error) {
	sessionToken, err = randomToken()
	if err != nil {
		return "", "", err
	}
	csrfToken, err = randomToken()
	if err != nil {
		return "", "", err
	}
	session := &domain.AdminSession{
		ID:                newSessionID(),
		AdminUserID:       user.ID,
		TokenHash:         hashToken(sessionToken),
		CSRFTokenHash:     hashToken(csrfToken),
		AbsoluteExpiresAt: now.Add(u.opt.AbsoluteTTL),
		LastSeenAt:        now,
		IdleExpiresAt:     now.Add(u.opt.IdleTTL),
	}
	if err := u.repos.AdminSessions.Create(ctx, session); err != nil {
		return "", "", err
	}
	return sessionToken, csrfToken, nil
}

// Principal is the authenticated administrator for one request.
type Principal struct {
	User      domain.AdminUser
	Roles     []string
	Session   *domain.AdminSession
	ViaCookie bool
}

// RequestCredentials carries the raw inbound credentials of one request.
type RequestCredentials struct {
	SessionToken  string
	BearerToken   string
	CSRFHeader    string
	SourceIP      string
	UserAgent     string
	CorrelationID string
	// StateChanging marks POST/PUT/PATCH/DELETE.
	StateChanging bool
	// AllowPasswordChange lets a must_change_password account reach the
	// password-change and logout endpoints; every other endpoint still gets
	// PASSWORD_CHANGE_REQUIRED.
	AllowPasswordChange bool
}

// Authenticate resolves the caller from a session cookie or a Bearer JWT.
//
// Cookie + Bearer in the same request is rejected as AUTH_AMBIGUOUS_CREDENTIAL.
func (u *UseCase) Authenticate(ctx context.Context, cred RequestCredentials) (*Principal, error) {
	if cred.SessionToken != "" && cred.BearerToken != "" {
		return nil, ambiguousCredentialError()
	}
	switch {
	case cred.SessionToken != "":
		return u.authenticateCookie(ctx, cred)
	case cred.BearerToken != "":
		return u.authenticateBearer(ctx, cred)
	default:
		return nil, authRequiredError()
	}
}

func (u *UseCase) authenticateCookie(ctx context.Context, cred RequestCredentials) (*Principal, error) {
	now := u.clock.Now().UTC()
	session, err := u.repos.AdminSessions.GetByTokenHash(ctx, hashToken(cred.SessionToken))
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, invalidCredentialError()
		}
		return nil, err
	}
	if session.Revoked || now.After(session.AbsoluteExpiresAt) || now.After(session.IdleExpiresAt) {
		return nil, invalidCredentialError()
	}
	// State-changing requests must present the session-bound CSRF token. The
	// first-login forced password change is not exempt.
	if cred.StateChanging {
		if cred.CSRFHeader == "" || !constantTimeEqual(hashToken(cred.CSRFHeader), session.CSRFTokenHash) {
			return nil, csrfInvalidError()
		}
	}
	user, err := u.repos.AdminUsers.Get(ctx, session.AdminUserID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, invalidCredentialError()
		}
		return nil, err
	}
	if user.Status != domain.AdminUserStatusActive {
		return nil, invalidCredentialError()
	}
	if user.MustChangePassword && !cred.AllowPasswordChange {
		return nil, passwordChangeRequiredError()
	}
	// Sliding idle window.
	idle := now.Add(u.opt.IdleTTL)
	if idle.After(session.AbsoluteExpiresAt) {
		idle = session.AbsoluteExpiresAt
	}
	if err := u.repos.AdminSessions.Touch(ctx, session.ID, now, idle); err != nil {
		return nil, err
	}
	roles, err := u.repos.Roles.RolesForUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &Principal{User: *user, Roles: roles, Session: session, ViaCookie: true}, nil
}

func (u *UseCase) authenticateBearer(ctx context.Context, cred RequestCredentials) (*Principal, error) {
	claims, err := u.signer.Verify(ctx, cred.BearerToken)
	if err != nil {
		return nil, invalidCredentialError()
	}
	user, err := u.repos.AdminUsers.Get(ctx, claims.Subject)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return nil, invalidCredentialError()
		}
		return nil, err
	}
	if user.Status != domain.AdminUserStatusActive || claims.Version != user.AuthVersion {
		return nil, invalidCredentialError()
	}
	if user.MustChangePassword && !cred.AllowPasswordChange {
		return nil, passwordChangeRequiredError()
	}
	roles, err := u.repos.Roles.RolesForUser(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	return &Principal{User: *user, Roles: roles}, nil
}

// Logout invalidates the current cookie session. A Bearer-only logout performs
// no revocation (v0.3 has no jti blacklist).
func (u *UseCase) Logout(ctx context.Context, cred RequestCredentials) error {
	if cred.SessionToken == "" {
		if cred.BearerToken == "" {
			return authRequiredError()
		}
		// Bearer logout has no effect on any token state.
		u.auditAction(ctx, cred, "admin.logout", "")
		return nil
	}
	session, err := u.repos.AdminSessions.GetByTokenHash(ctx, hashToken(cred.SessionToken))
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return authRequiredError()
		}
		return err
	}
	if err := u.repos.AdminSessions.Revoke(ctx, session.ID); err != nil {
		return err
	}
	u.auditAction(ctx, cred, "admin.logout", "")
	return nil
}

// ChangePasswordInput is one forced/voluntary password change.
type ChangePasswordInput struct {
	OldPassword string
	NewPassword string
}

// ChangePassword verifies the old password, stores a new Argon2id hash,
// increments ver and invalidates every session and existing admin JWT of the
// user. It never reissues a session, JWT or CSRF token.
func (u *UseCase) ChangePassword(ctx context.Context, p *Principal, in ChangePasswordInput) (*Principal, error) {
	// Cookie sessions are forced through the CSRF check in Authenticate before
	// reaching here; a Bearer-authenticated principal is exempt from CSRF per
	// the contract but must still prove the old password. Either way the
	// operation re-verifies the old password below.
	if p == nil || p.User.ID == "" {
		return nil, authRequiredError()
	}
	if strings.TrimSpace(in.NewPassword) == "" {
		return nil, invalidArgumentsError("new password is required")
	}
	user, err := u.repos.AdminUsers.Get(ctx, p.User.ID)
	if err != nil {
		return nil, err
	}
	ok, err := u.hasher.Verify(ctx, user.PasswordHash, in.OldPassword)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, invalidCredentialError()
	}
	newHash, err := u.hasher.Hash(ctx, in.NewPassword)
	if err != nil {
		return nil, err
	}
	now := u.clock.Now().UTC()
	user.PasswordHash = newHash
	user.MustChangePassword = false
	user.AuthVersion++
	user.UpdatedAt = now
	if err := u.repos.AdminUsers.Update(ctx, user); err != nil {
		return nil, err
	}
	// Invalidate every session of the user, including the current one.
	if err := u.repos.AdminSessions.RevokeAllForUser(ctx, user.ID); err != nil {
		return nil, err
	}
	u.auditActionWithID(ctx, user.ID, "", "admin.password.changed", "")
	return &Principal{User: *user, Roles: p.Roles}, nil
}

// ---- errors ----

func invalidCredentialError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthentication, domain.CodeAuthInvalidCredential, "invalid credential")
}

func authRequiredError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthentication, domain.CodeAuthRequired, "authentication required")
}

func ambiguousCredentialError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthentication, domain.CodeAuthAmbiguousCredential, "multiple credentials supplied")
}

func csrfInvalidError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthorization, domain.CodeCSRFInvalid, "CSRF token missing or invalid")
}

func passwordChangeRequiredError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthentication, domain.CodePasswordChangeRequired, "initial password change required")
}

func invalidArgumentsError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, message)
}

// ThrottledError is a GatewayError that additionally carries the Retry-After
// hint so the HTTP layer can emit the header without re-deriving it. The outward
// code stays AUTH_INVALID_CREDENTIAL.
type ThrottledError struct {
	*domain.GatewayError
	RetryAfter time.Duration
}

// Unwrap exposes the embedded GatewayError so errors.As/Is and HasCode work.
func (e *ThrottledError) Unwrap() error { return e.GatewayError }

func throttleError(retryAfter time.Duration) error {
	if retryAfter <= 0 {
		retryAfter = time.Second
	}
	return &ThrottledError{GatewayError: invalidCredentialError(), RetryAfter: retryAfter}
}

func (u *UseCase) internal(ctx context.Context, in LoginInput, msg string) error {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, msg)
}

// ---- audit ----

func (u *UseCase) auditLogin(ctx context.Context, in LoginInput, action, reasonDetail string) {
	details := map[string]any{}
	if reasonDetail != "" {
		details["reason_detail"] = reasonDetail
	}
	u.writeAudit(ctx, domain.AuditActorAnonymous, "", action, domain.AuditResourceAdminUser, "", reasonDetail, in.SourceIP, in.UserAgent, in.CorrelationID, details)
}

func (u *UseCase) auditLocked(ctx context.Context, in LoginInput, reason string) {
	detail := "ACC_LOCKED"
	if reason == "ip" {
		detail = "IP_THROTTLED"
	}
	u.auditLogin(ctx, in, "admin.login.locked", detail)
}

func (u *UseCase) auditAction(ctx context.Context, cred RequestCredentials, action, reasonDetail string) {
	u.auditActionWithID(ctx, "", cred.SourceIP, action, reasonDetail)
}

func (u *UseCase) auditActionWithID(ctx context.Context, actorID, sourceIP, action, reasonDetail string) {
	details := map[string]any{}
	if reasonDetail != "" {
		details["reason_detail"] = reasonDetail
	}
	actorType := domain.AuditActorAdminUser
	if actorID == "" {
		actorType = domain.AuditActorSystem
		actorID = "system"
	}
	u.writeAudit(ctx, actorType, actorID, action, domain.AuditResourceAdminUser, "", reasonDetail, sourceIP, "", "", details)
}

func (u *UseCase) writeAudit(ctx context.Context, actorType domain.AuditActorType, actorID, action, resourceType, resourceID, reason, sourceIP, userAgent, correlationID string, details map[string]any) {
	if u.audit == nil {
		return
	}
	id, err := randomAuditID()
	if err != nil {
		return
	}
	ev := domain.AuditEvent{
		AuditID:       id,
		OccurredAt:    u.clock.Now().UTC(),
		ActorType:     actorType,
		ActorID:       actorID,
		Action:        action,
		ResourceType:  resourceType,
		ResourceID:    resourceID,
		Outcome:       outcomeFor(action),
		ReasonCode:    reason,
		SourceIP:      sourceIP,
		UserAgent:     domain.TruncateAuditUserAgent(userAgent),
		CorrelationID: correlationID,
		Details:       details,
	}
	// Login/audit failures are passive: they must never fail the response.
	_ = u.audit.WritePassive(ctx, &ev)
}

func outcomeFor(action string) domain.AuditOutcome {
	switch action {
	case "admin.login.failure", "admin.login.locked":
		return domain.AuditOutcomeFailure
	default:
		return domain.AuditOutcomeSuccess
	}
}

// ---- helpers ----

func randomToken() (string, error) {
	buf := make([]byte, 32) // 256-bit
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("adminauth: token generation failed: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func randomAuditID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func newSessionID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "session-fallback"
	}
	return hex.EncodeToString(buf)
}

// hashToken returns the hex SHA-256 of a session or CSRF token.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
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
