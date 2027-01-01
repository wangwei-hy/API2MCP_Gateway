package clientauth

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

type fakeClients struct {
	clients map[string]*domain.Client
	roles   map[string][]string
}

func (f *fakeClients) Create(context.Context, *domain.Client) error { return nil }
func (f *fakeClients) Get(_ context.Context, id string) (*domain.Client, error) {
	c, ok := f.clients[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *c
	return &clone, nil
}
func (f *fakeClients) List(context.Context, ports.Page) ([]domain.Client, int, error) {
	return nil, 0, nil
}
func (f *fakeClients) Update(context.Context, *domain.Client) error { return nil }
func (f *fakeClients) Delete(context.Context, string) error         { return nil }
func (f *fakeClients) RolesForClient(_ context.Context, id string) ([]string, error) {
	return f.roles[id], nil
}
func (f *fakeClients) BindRole(context.Context, *domain.ClientRoleBinding) error { return nil }
func (f *fakeClients) UnbindRole(context.Context, string, string) error          { return nil }

type fakeKeys struct {
	mu   sync.Mutex
	rows map[string]*domain.ClientApiKey
}

func (f *fakeKeys) Create(_ context.Context, k *domain.ClientApiKey) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	clone := *k
	f.rows[k.KeyHash] = &clone
	return nil
}
func (f *fakeKeys) Get(_ context.Context, id string) (*domain.ClientApiKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.rows {
		if k.ID == id {
			clone := *k
			return &clone, nil
		}
	}
	return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
}
func (f *fakeKeys) GetByKeyHash(_ context.Context, hash string) (*domain.ClientApiKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k, ok := f.rows[hash]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *k
	return &clone, nil
}
func (f *fakeKeys) ListByClient(context.Context, string) ([]domain.ClientApiKey, error) {
	return nil, nil
}
func (f *fakeKeys) UpdateStatus(_ context.Context, k *domain.ClientApiKey) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.rows {
		if existing.ID == k.ID {
			existing.Status = k.Status
			existing.FailedCount = k.FailedCount
			existing.BackoffUntil = k.BackoffUntil
			return nil
		}
	}
	return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
}
func (f *fakeKeys) UpdateKeyMaterial(_ context.Context, k *domain.ClientApiKey) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	clone := *k
	for h, existing := range f.rows {
		if existing.ID == k.ID {
			delete(f.rows, h)
		}
	}
	f.rows[k.KeyHash] = &clone
	return nil
}
func (f *fakeKeys) FindPrefixes(context.Context, string) ([]domain.ClientApiKey, error) {
	return nil, nil
}
func (f *fakeKeys) Delete(context.Context, string) error { return nil }

type fakeMappings struct {
	mappings map[string]*domain.ClientJwtIdentityMapping
}

func (f *fakeMappings) Create(context.Context, *domain.ClientJwtIdentityMapping) error { return nil }
func (f *fakeMappings) GetBySubject(_ context.Context, iss, sub string) (*domain.ClientJwtIdentityMapping, error) {
	m, ok := f.mappings[iss+"|"+sub]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *m
	return &clone, nil
}
func (f *fakeMappings) ListByClient(context.Context, string) ([]domain.ClientJwtIdentityMapping, error) {
	return nil, nil
}
func (f *fakeMappings) Get(_ context.Context, id string) (*domain.ClientJwtIdentityMapping, error) {
	for _, m := range f.mappings {
		if m.ID == id {
			clone := *m
			return &clone, nil
		}
	}
	return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
}
func (f *fakeMappings) List(context.Context, ports.Page) ([]domain.ClientJwtIdentityMapping, int, error) {
	return nil, 0, nil
}
func (f *fakeMappings) Update(context.Context, *domain.ClientJwtIdentityMapping) error { return nil }
func (f *fakeMappings) Delete(context.Context, string) error                           { return nil }

type fakeJWT struct {
	claims ports.TokenClaims
	err    error
}

func (f *fakeJWT) Verify(context.Context, string) (ports.TokenClaims, error) {
	return f.claims, f.err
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
func (a *fakeAudit) find(action string) []domain.AuditEvent {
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

func newHarness(t *testing.T) (*UseCase, *fakeKeys, *fakeClients, *fakeAudit, *fixedClock, *fakeJWT) {
	t.Helper()
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	clients := &fakeClients{
		clients: map[string]*domain.Client{"cli-1": {ID: "cli-1", Name: "svc", Status: "active"}},
		roles:   map[string][]string{"cli-1": {domain.RoleIDAuditor}},
	}
	keys := &fakeKeys{rows: map[string]*domain.ClientApiKey{}}
	maps := &fakeMappings{mappings: map[string]*domain.ClientJwtIdentityMapping{
		"iss|sub": {ID: "m1", Issuer: "iss", Subject: "sub", ClientID: "cli-1"},
	}}
	jwt := &fakeJWT{claims: ports.TokenClaims{Issuer: "iss", Subject: "sub"}}
	audit := &fakeAudit{}
	clock := &fixedClock{t: now}
	limiter := NewFailureLimiter(clock, 20, 5*time.Minute, 15*time.Minute)
	uc, err := New(Options{
		Repository: ports.Repositories{Clients: clients, ClientAPIKeys: keys, ClientJWTIdentityMaps: maps},
		JWT:        jwt, Limiter: limiter, Audit: audit, Clock: clock,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return uc, keys, clients, audit, clock, jwt
}

func TestAPIKeyLifecycle(t *testing.T) {
	uc, keys, _, audit, clock, _ := newHarness(t)
	secret, err := uc.CreateAPIKey(context.Background(), CreateAPIKeyInput{ClientID: "cli-1", Name: "primary"})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if !strings.HasPrefix(secret.APIKey, "v03key_") || len(secret.APIKey) < 40 {
		t.Fatalf("api key shape = %q", secret.APIKey)
	}
	if secret.Prefix != secret.APIKey[:8] || secret.Last4 != secret.APIKey[len(secret.APIKey)-4:] {
		t.Fatalf("prefix/last4 mismatch: %+v", secret)
	}
	// The plaintext is never stored; only its hash is.
	for hash := range keys.rows {
		if strings.Contains(hash, secret.APIKey) {
			t.Fatal("plaintext key stored in the row key")
		}
	}

	// Authenticate with the plaintext.
	id, err := uc.Authenticate(context.Background(), RequestCredentials{APIKey: secret.APIKey, SourceIP: "1.1.1.1"})
	if err != nil || id.ClientID != "cli-1" || len(id.Roles) != 1 {
		t.Fatalf("Authenticate = (%+v,%v)", id, err)
	}
	if n := len(audit.find("apikey.created")); n != 1 {
		t.Fatalf("apikey.created audit = %d", n)
	}
	if n := len(audit.find("client.authn.success")); n != 1 {
		t.Fatalf("client.authn.success audit = %d", n)
	}

	// Rotate: the old secret stops working immediately.
	rotated, err := uc.RotateAPIKey(context.Background(), secret.ID, "1.1.1.1", "")
	if err != nil {
		t.Fatalf("RotateAPIKey: %v", err)
	}
	if rotated.APIKey == secret.APIKey {
		t.Fatal("rotation must issue a new plaintext")
	}
	if _, err := uc.Authenticate(context.Background(), RequestCredentials{APIKey: secret.APIKey, SourceIP: "1.1.1.1"}); err == nil {
		t.Fatal("old key must be invalid immediately after rotation")
	}
	if _, err := uc.Authenticate(context.Background(), RequestCredentials{APIKey: rotated.APIKey, SourceIP: "1.1.1.1"}); err != nil {
		t.Fatalf("rotated key rejected: %v", err)
	}

	// Disable: fails uniformly.
	if err := uc.SetAPIKeyStatus(context.Background(), rotated.ID, false, "1.1.1.1", ""); err != nil {
		t.Fatalf("SetAPIKeyStatus false: %v", err)
	}
	_, err = uc.Authenticate(context.Background(), RequestCredentials{APIKey: rotated.APIKey, SourceIP: "1.1.1.1"})
	if !domain.HasCode(err, domain.CodeAuthInvalidCredential) {
		t.Fatalf("disabled key err = %v, want AUTH_INVALID_CREDENTIAL", err)
	}
	// Re-enable.
	if err := uc.SetAPIKeyStatus(context.Background(), rotated.ID, true, "1.1.1.1", ""); err != nil {
		t.Fatalf("SetAPIKeyStatus true: %v", err)
	}
	if _, err := uc.Authenticate(context.Background(), RequestCredentials{APIKey: rotated.APIKey, SourceIP: "1.1.1.1"}); err != nil {
		t.Fatalf("re-enabled key rejected: %v", err)
	}
	_ = clock
}

func TestAPIKeyExpiry(t *testing.T) {
	uc, _, _, _, clock, _ := newHarness(t)
	expired := clock.t.Add(-time.Minute)
	secret, err := uc.CreateAPIKey(context.Background(), CreateAPIKeyInput{ClientID: "cli-1", Name: "short", ExpiresAt: &expired})
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if _, err := uc.Authenticate(context.Background(), RequestCredentials{APIKey: secret.APIKey, SourceIP: "1.1.1.1"}); err == nil {
		t.Fatal("expired key must be rejected")
	}
}

func TestClientJWTMappingRequired(t *testing.T) {
	uc, _, _, audit, _, jwt := newHarness(t)
	// A mapped (iss,sub) authenticates and uses client_id as actor_id.
	id, err := uc.Authenticate(context.Background(), RequestCredentials{BearerToken: "tok", SourceIP: "2.2.2.2"})
	if err != nil || id.ClientID != "cli-1" {
		t.Fatalf("mapped JWT = (%+v,%v)", id, err)
	}
	// An unmapped subject is rejected with JWT_MAPPING_MISSING and never creates
	// a Client.
	jwt.claims = ports.TokenClaims{Issuer: "iss", Subject: "unknown"}
	_, err = uc.Authenticate(context.Background(), RequestCredentials{BearerToken: "tok", SourceIP: "2.2.2.2"})
	if !domain.HasCode(err, domain.CodeAuthInvalidCredential) {
		t.Fatalf("unmapped err = %v, want AUTH_INVALID_CREDENTIAL", err)
	}
	found := false
	for _, e := range audit.find("client.authn.failure") {
		if e.ReasonCode == "JWT_MAPPING_MISSING" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected JWT_MAPPING_MISSING audit")
	}

	// Invalid signature is rejected.
	jwt.claims = ports.TokenClaims{Issuer: "iss", Subject: "sub"}
	jwt.err = errors.New("bad signature")
	if _, err := uc.Authenticate(context.Background(), RequestCredentials{BearerToken: "tok", SourceIP: "2.2.2.2"}); err == nil {
		t.Fatal("invalid JWT must be rejected")
	}
}

func TestBothCredentialsAmbiguous(t *testing.T) {
	uc, _, _, _, _, _ := newHarness(t)
	_, err := uc.Authenticate(context.Background(), RequestCredentials{APIKey: "k", BearerToken: "t"})
	if !domain.HasCode(err, domain.CodeAuthAmbiguousCredential) {
		t.Fatalf("err = %v, want AUTH_AMBIGUOUS_CREDENTIAL", err)
	}
}

func TestFailureThrottleAfterTwenty(t *testing.T) {
	uc, _, _, audit, clock, _ := newHarness(t)
	for i := 0; i < 20; i++ {
		_, _ = uc.Authenticate(context.Background(), RequestCredentials{APIKey: "v03key_bad", SourceIP: "9.9.9.9"})
	}
	_, err := uc.Authenticate(context.Background(), RequestCredentials{APIKey: "v03key_bad", SourceIP: "9.9.9.9"})
	if !domain.HasCode(err, domain.CodeAuthInvalidCredential) {
		t.Fatalf("err = %v, want AUTH_INVALID_CREDENTIAL", err)
	}
	found := false
	for _, e := range audit.find("client.authn.failure") {
		if e.ReasonCode == "AUTHRATE_LIMITED" {
			found = true
		}
	}
	if !found {
		t.Fatal("expected AUTHRATE_LIMITED audit")
	}
	// After backoff the IP recovers.
	clock.t = clock.t.Add(16 * time.Minute)
	if _, err := uc.Authenticate(context.Background(), RequestCredentials{APIKey: "v03key_bad", SourceIP: "9.9.9.9"}); domain.HasCode(err, domain.CodeInternal) {
		t.Fatalf("unexpected internal error after backoff: %v", err)
	}
}
