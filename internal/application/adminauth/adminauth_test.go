package adminauth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// ---- fakes ----

type fakeUsers struct {
	byName map[string]*domain.AdminUser
	byID   map[string]*domain.AdminUser
}

func (f *fakeUsers) Create(context.Context, *domain.AdminUser) error { return nil }
func (f *fakeUsers) Get(_ context.Context, id string) (*domain.AdminUser, error) {
	u, ok := f.byID[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *u
	return &clone, nil
}
func (f *fakeUsers) GetByUsername(_ context.Context, name string) (*domain.AdminUser, error) {
	u, ok := f.byName[name]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *u
	return &clone, nil
}
func (f *fakeUsers) List(context.Context, ports.Page) ([]domain.AdminUser, int, error) {
	return nil, 0, nil
}
func (f *fakeUsers) Update(_ context.Context, u *domain.AdminUser) error {
	clone := *u
	f.byID[u.ID] = &clone
	f.byName[u.Username] = &clone
	return nil
}
func (f *fakeUsers) Delete(context.Context, string) error { return nil }
func (f *fakeUsers) CountActiveAdministrators(context.Context) (int, error) {
	return len(f.byID), nil
}

type fakeSessions struct {
	mu   sync.Mutex
	rows map[string]*domain.AdminSession
}

func (f *fakeSessions) Create(_ context.Context, s *domain.AdminSession) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	clone := *s
	f.rows[s.TokenHash] = &clone
	return nil
}
func (f *fakeSessions) GetByTokenHash(_ context.Context, h string) (*domain.AdminSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[h]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *s
	return &clone, nil
}
func (f *fakeSessions) ListByUser(context.Context, string) ([]domain.AdminSession, error) {
	return nil, nil
}
func (f *fakeSessions) Touch(_ context.Context, id string, lastSeen, idle time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.rows {
		if s.ID == id {
			s.LastSeenAt, s.IdleExpiresAt = lastSeen, idle
		}
	}
	return nil
}
func (f *fakeSessions) Revoke(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.rows {
		if s.ID == id {
			s.Revoked = true
		}
	}
	return nil
}
func (f *fakeSessions) RevokeAllForUser(_ context.Context, uid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.rows {
		if s.AdminUserID == uid {
			s.Revoked = true
		}
	}
	return nil
}
func (f *fakeSessions) DeleteExpired(context.Context, time.Time) error { return nil }

type fakeRoles struct{ roles map[string][]string }

func (f *fakeRoles) Create(context.Context, *domain.Role) error { return nil }
func (f *fakeRoles) Get(context.Context, string) (*domain.Role, error) {
	return nil, nil
}
func (f *fakeRoles) GetByName(context.Context, string) (*domain.Role, error) { return nil, nil }
func (f *fakeRoles) List(context.Context) ([]domain.Role, error)             { return nil, nil }
func (f *fakeRoles) UpdatePermissionSet(context.Context, string, []string) error {
	return nil
}
func (f *fakeRoles) Delete(context.Context, string) error             { return nil }
func (f *fakeRoles) PermissionKeys(context.Context) ([]string, error) { return nil, nil }
func (f *fakeRoles) RolesForUser(_ context.Context, uid string) ([]string, error) {
	return f.roles[uid], nil
}
func (f *fakeRoles) BindRole(context.Context, *domain.RoleBinding) error { return nil }
func (f *fakeRoles) UnbindRole(context.Context, string, string) error    { return nil }

type fakeHasher struct{}

func (fakeHasher) Hash(_ context.Context, password string) (string, error) {
	return "HASH:" + password, nil
}
func (fakeHasher) Verify(_ context.Context, encoded, password string) (bool, error) {
	return encoded == "HASH:"+password, nil
}

type fakeSigner struct {
	mu     sync.Mutex
	issued map[string]issuedToken
}

type issuedToken struct {
	ver     int64
	expires time.Time
}

func newFakeSigner() *fakeSigner { return &fakeSigner{issued: map[string]issuedToken{}} }

func (s *fakeSigner) Sign(_ context.Context, subject string, ver int64) (SignedToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token := "admin-jwt:" + subject + ":" + itoa(ver)
	s.issued[token] = issuedToken{ver: ver}
	return SignedToken{Token: token, ExpiresIn: 3600}, nil
}
func (s *fakeSigner) Verify(_ context.Context, raw string) (ports.TokenClaims, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	parts := strings.SplitN(strings.TrimPrefix(raw, "admin-jwt:"), ":", 2)
	if len(parts) != 2 || !strings.HasPrefix(raw, "admin-jwt:") {
		return ports.TokenClaims{}, errors.New("bad token")
	}
	issued, ok := s.issued[raw]
	if !ok {
		return ports.TokenClaims{}, errors.New("unknown token")
	}
	return ports.TokenClaims{Subject: parts[0], Version: issued.ver}, nil
}

type fakeAudit struct {
	mu     sync.Mutex
	events []domain.AuditEvent
}

func (a *fakeAudit) WriteCritical(_ context.Context, e *domain.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, *e)
	return nil
}
func (a *fakeAudit) WritePassive(_ context.Context, e *domain.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, *e)
	return nil
}
func (a *fakeAudit) actions(action string) []domain.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []domain.AuditEvent
	for _, e := range a.events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time { return c.t }

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	return string(b)
}

// harness assembles the use case with an active admin.
type harness struct {
	uc       *UseCase
	users    *fakeUsers
	sessions *fakeSessions
	signer   *fakeSigner
	audit    *fakeAudit
	clock    *fixedClock
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	user := &domain.AdminUser{ID: "adm-1", Username: "admin", PasswordHash: "HASH:correct",
		Status: domain.AdminUserStatusActive, AuthVersion: 1}
	users := &fakeUsers{
		byName: map[string]*domain.AdminUser{"admin": user},
		byID:   map[string]*domain.AdminUser{"adm-1": user},
	}
	sessions := &fakeSessions{rows: map[string]*domain.AdminSession{}}
	roles := &fakeRoles{roles: map[string][]string{"adm-1": {domain.RoleIDAdministrator}}}
	signer := newFakeSigner()
	audit := &fakeAudit{}
	clock := &fixedClock{t: now}
	limiter := NewFailureLimiter(FailureLimiterOptions{Clock: clock, AccountThreshold: 5, AccountWindow: 5 * time.Minute, AccountLock: 15 * time.Minute,
		IPThreshold: 20, IPWindow: 5 * time.Minute, IPBackoff: 15 * time.Minute})
	uc, err := New(Options{
		Repository:     ports.Repositories{AdminUsers: users, AdminSessions: sessions, Roles: roles},
		PasswordHasher: fakeHasher{}, Signer: signer, Limiter: limiter, Audit: audit, Clock: clock,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return &harness{uc: uc, users: users, sessions: sessions, signer: signer, audit: audit, clock: clock}
}

func TestLoginSuccessIssuesSessionAndJWT(t *testing.T) {
	h := newHarness(t)
	res, err := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if res.AdminJWT == "" || res.TokenType != "Bearer" || res.ExpiresIn != 3600 || res.CSRFToken == "" {
		t.Fatalf("login result = %+v", res)
	}
	if !strings.HasPrefix(res.Cookies.SessionCookie, "api2mcp_session=") ||
		!strings.HasPrefix(res.Cookies.CSRFCookie, "api2mcp_csrf=") {
		t.Fatalf("cookies = %+v", res.Cookies)
	}
	if len(h.sessions.rows) != 1 {
		t.Fatalf("sessions = %d, want 1", len(h.sessions.rows))
	}
	if n := len(h.audit.actions("admin.login.success")); n != 1 {
		t.Fatalf("admin.login.success audit = %d", n)
	}
	// The session token is never stored in plaintext (only its hash key exists).
	for hash := range h.sessions.rows {
		if strings.Contains(hash, "api2mcp_session") {
			t.Fatal("session row key must be a hash, not the token")
		}
	}
}

func TestLoginBadCredentialUnifiedAndAudited(t *testing.T) {
	h := newHarness(t)
	_, err := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "wrong", SourceIP: "127.0.0.1"})
	if !domain.HasCode(err, domain.CodeAuthInvalidCredential) {
		t.Fatalf("err = %v, want AUTH_INVALID_CREDENTIAL", err)
	}
	// Unknown user yields the same error.
	_, err2 := h.uc.Login(context.Background(), LoginInput{Username: "ghost", Password: "x", SourceIP: "127.0.0.1"})
	if !domain.HasCode(err2, domain.CodeAuthInvalidCredential) {
		t.Fatalf("unknown user err = %v, want AUTH_INVALID_CREDENTIAL", err2)
	}
	failures := h.audit.actions("admin.login.failure")
	if len(failures) != 2 {
		t.Fatalf("failure audits = %d, want 2", len(failures))
	}
	for _, e := range failures {
		if e.Details["reason_detail"] != "BAD_CREDENTIAL" {
			t.Fatalf("reason_detail = %v", e.Details["reason_detail"])
		}
	}
}

func TestAccountLockAfterFiveFailures(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 5; i++ {
		_, _ = h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "wrong", SourceIP: "127.0.0.1"})
	}
	// The 6th attempt, even with the correct password, is locked.
	_, err := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	if !domain.HasCode(err, domain.CodeAuthInvalidCredential) {
		t.Fatalf("err = %v, want AUTH_INVALID_CREDENTIAL", err)
	}
	locked := h.audit.actions("admin.login.locked")
	if len(locked) == 0 || locked[0].Details["reason_detail"] != "ACC_LOCKED" {
		t.Fatalf("locked audit = %+v", locked)
	}
	// After the lock expires the account works again.
	h.clock.t = h.clock.t.Add(16 * time.Minute)
	if _, err := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"}); err != nil {
		t.Fatalf("after lock expiry: %v", err)
	}
}

func TestIPThrottleAfterTwentyFailures(t *testing.T) {
	h := newHarness(t)
	// 20 failures distributed across distinct usernames so the account
	// mechanism never trips.
	for i := 0; i < 20; i++ {
		_, _ = h.uc.Login(context.Background(), LoginInput{Username: "user" + itoa(int64(i)), Password: "x", SourceIP: "10.0.0.9"})
	}
	_, err := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "10.0.0.9"})
	if !domain.HasCode(err, domain.CodeAuthInvalidCredential) {
		t.Fatalf("err = %v, want AUTH_INVALID_CREDENTIAL", err)
	}
	locked := h.audit.actions("admin.login.locked")
	found := false
	for _, e := range locked {
		if e.Details["reason_detail"] == "IP_THROTTLED" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected IP_THROTTLED audit, got %+v", locked)
	}
}

func TestSessionExpiryAndRevocation(t *testing.T) {
	h := newHarness(t)
	res, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	token := strings.TrimPrefix(res.Cookies.SessionCookie, "api2mcp_session=")
	csrf := res.CSRFToken

	// Valid request.
	p, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: token})
	if err != nil || p.User.ID != "adm-1" {
		t.Fatalf("Authenticate = (%+v,%v)", p, err)
	}
	// Idle expiry.
	h.clock.t = h.clock.t.Add(31 * time.Minute)
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: token}); err == nil {
		t.Fatal("idle expiry must reject the session")
	}
	// A fresh login then revoked via logout.
	h.clock.t = time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)
	res2, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	token2 := strings.TrimPrefix(res2.Cookies.SessionCookie, "api2mcp_session=")
	if err := h.uc.Logout(context.Background(), RequestCredentials{SessionToken: token2}); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: token2}); err == nil {
		t.Fatal("logout must revoke the current session")
	}
	_ = csrf
}

func TestCSRFRequiredForStateChangingCookieRequests(t *testing.T) {
	h := newHarness(t)
	res, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	token := strings.TrimPrefix(res.Cookies.SessionCookie, "api2mcp_session=")
	csrf := res.CSRFToken

	// Missing CSRF on a state-changing request.
	_, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: token, StateChanging: true})
	if !domain.HasCode(err, domain.CodeCSRFInvalid) {
		t.Fatalf("missing CSRF err = %v, want CSRF_INVALID", err)
	}
	// Wrong CSRF.
	_, err = h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: token, StateChanging: true, CSRFHeader: "wrong"})
	if !domain.HasCode(err, domain.CodeCSRFInvalid) {
		t.Fatalf("wrong CSRF err = %v, want CSRF_INVALID", err)
	}
	// Correct CSRF.
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: token, StateChanging: true, CSRFHeader: csrf}); err != nil {
		t.Fatalf("valid CSRF rejected: %v", err)
	}
	// Read-only request does not require CSRF.
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: token}); err != nil {
		t.Fatalf("read-only request rejected: %v", err)
	}
}

func TestCookieAndBearerAmbiguity(t *testing.T) {
	h := newHarness(t)
	_, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: "s", BearerToken: "b"})
	if !domain.HasCode(err, domain.CodeAuthAmbiguousCredential) {
		t.Fatalf("err = %v, want AUTH_AMBIGUOUS_CREDENTIAL", err)
	}
}

func TestBearerAuthChecksVerAndStatus(t *testing.T) {
	h := newHarness(t)
	res, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	// Valid Bearer.
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{BearerToken: res.AdminJWT}); err != nil {
		t.Fatalf("valid bearer rejected: %v", err)
	}
	// Bumping ver invalidates the old token immediately.
	user := h.users.byID["adm-1"]
	user.AuthVersion = 2
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{BearerToken: res.AdminJWT}); err == nil {
		t.Fatal("stale ver token must be rejected")
	}
}

func TestChangePasswordBumpsVerAndRevokesAllSessions(t *testing.T) {
	h := newHarness(t)
	// Session A.
	resA, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	tokenA := strings.TrimPrefix(resA.Cookies.SessionCookie, "api2mcp_session=")
	// Session B.
	resB, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	tokenB := strings.TrimPrefix(resB.Cookies.SessionCookie, "api2mcp_session=")

	principal, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: tokenA, StateChanging: true, CSRFHeader: resA.CSRFToken})
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if _, err := h.uc.ChangePassword(context.Background(), principal, ChangePasswordInput{OldPassword: "correct", NewPassword: "next"}); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}
	if got := h.users.byID["adm-1"].AuthVersion; got != 2 {
		t.Fatalf("AuthVersion = %d, want 2", got)
	}
	// Both sessions must be invalid.
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: tokenA}); err == nil {
		t.Fatal("session A must be invalid after password change")
	}
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: tokenB}); err == nil {
		t.Fatal("session B must be invalid after password change")
	}
	// Old JWT invalid.
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{BearerToken: resA.AdminJWT}); err == nil {
		t.Fatal("old JWT must be invalid after password change")
	}
}

func TestThrottleErrorCarriesRetryAfter(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 5; i++ {
		_, _ = h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "wrong", SourceIP: "127.0.0.1"})
	}
	_, err := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	if !domain.HasCode(err, domain.CodeAuthInvalidCredential) {
		t.Fatalf("err = %v, want AUTH_INVALID_CREDENTIAL", err)
	}
	var throttled *ThrottledError
	if !errors.As(err, &throttled) {
		t.Fatalf("err = %v, want *ThrottledError", err)
	}
	if throttled.RetryAfter <= 0 || throttled.RetryAfter > 15*time.Minute {
		t.Fatalf("RetryAfter = %s, want (0,15m]", throttled.RetryAfter)
	}
}

func TestBearerChangePassword(t *testing.T) {
	h := newHarness(t)
	res, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	// Bearer-authenticated principal (no CSRF requirement).
	p, err := h.uc.Authenticate(context.Background(), RequestCredentials{BearerToken: res.AdminJWT})
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if _, err := h.uc.ChangePassword(context.Background(), p, ChangePasswordInput{OldPassword: "correct", NewPassword: "next"}); err != nil {
		t.Fatalf("bearer ChangePassword: %v", err)
	}
	if got := h.users.byID["adm-1"].AuthVersion; got != 2 {
		t.Fatalf("AuthVersion = %d, want 2", got)
	}
	// The old JWT is invalid immediately.
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{BearerToken: res.AdminJWT}); err == nil {
		t.Fatal("old JWT must be invalid after bearer password change")
	}
	// Wrong old password is rejected.
	res2, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "next", SourceIP: "127.0.0.1"})
	p2, _ := h.uc.Authenticate(context.Background(), RequestCredentials{BearerToken: res2.AdminJWT})
	if _, err := h.uc.ChangePassword(context.Background(), p2, ChangePasswordInput{OldPassword: "wrong", NewPassword: "x"}); err == nil {
		t.Fatal("wrong old password must be rejected")
	}
}

func TestMustChangePasswordBlocksOtherOperations(t *testing.T) {
	h := newHarness(t)
	user := h.users.byID["adm-1"]
	user.MustChangePassword = true
	res, err := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	token := strings.TrimPrefix(res.Cookies.SessionCookie, "api2mcp_session=")
	_, err = h.uc.Authenticate(context.Background(), RequestCredentials{SessionToken: token})
	if !domain.HasCode(err, domain.CodePasswordChangeRequired) {
		t.Fatalf("err = %v, want PASSWORD_CHANGE_REQUIRED", err)
	}
}

func TestBearerLogoutHasNoEffect(t *testing.T) {
	h := newHarness(t)
	res, _ := h.uc.Login(context.Background(), LoginInput{Username: "admin", Password: "correct", SourceIP: "127.0.0.1"})
	if err := h.uc.Logout(context.Background(), RequestCredentials{BearerToken: res.AdminJWT}); err != nil {
		t.Fatalf("bearer logout: %v", err)
	}
	if _, err := h.uc.Authenticate(context.Background(), RequestCredentials{BearerToken: res.AdminJWT}); err != nil {
		t.Fatalf("bearer token must stay valid after bearer logout: %v", err)
	}
}
