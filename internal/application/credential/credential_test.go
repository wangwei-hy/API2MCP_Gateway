package credential

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
	platformcrypto "github.com/api2mcp/gateway/internal/platform/crypto"
)

type fakeCredRepo struct {
	mu       sync.Mutex
	creds    map[string]*domain.Credential
	versions map[string][]domain.CredentialVersion
	refs     []ports.Reference
}

func newFakeCredRepo() *fakeCredRepo {
	return &fakeCredRepo{creds: map[string]*domain.Credential{}, versions: map[string][]domain.CredentialVersion{}}
}
func (f *fakeCredRepo) Create(_ context.Context, c *domain.Credential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	clone := *c
	f.creds[c.ID] = &clone
	return nil
}
func (f *fakeCredRepo) Get(_ context.Context, id string) (*domain.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.creds[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	clone := *c
	return &clone, nil
}
func (f *fakeCredRepo) List(context.Context, ports.Page) ([]domain.Credential, int, error) {
	return nil, 0, nil
}
func (f *fakeCredRepo) Update(_ context.Context, c *domain.Credential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	clone := *c
	f.creds[c.ID] = &clone
	return nil
}
func (f *fakeCredRepo) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.creds, id)
	return nil
}
func (f *fakeCredRepo) CreateVersion(_ context.Context, v *domain.CredentialVersion) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.versions[v.CredentialID] = append(f.versions[v.CredentialID], *v)
	return nil
}
func (f *fakeCredRepo) GetActiveVersion(_ context.Context, id string) (*domain.CredentialVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.creds[id]
	if !ok {
		return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "not found")
	}
	for _, v := range f.versions[id] {
		if v.Version == c.ActiveVersion {
			clone := v
			return &clone, nil
		}
	}
	return nil, domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "version not found")
}
func (f *fakeCredRepo) References(context.Context, string) ([]ports.Reference, error) {
	return f.refs, nil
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

func newUC(t *testing.T) (*UseCase, *fakeCredRepo, *fakeAudit) {
	t.Helper()
	repo := newFakeCredRepo()
	cipher, err := platformcrypto.NewCipher(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	audit := &fakeAudit{}
	uc, err := New(Options{Repository: ports.Repositories{Credentials: repo}, Cipher: cipher, Audit: audit,
		Clock: &fixedClock{t: time.Unix(1797811200, 0).UTC()}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return uc, repo, audit
}

func TestCreateRotateResolveThreeTypes(t *testing.T) {
	for _, tc := range []struct {
		typ      domain.CredentialType
		header   string
		wantHead string
	}{
		{domain.CredTypeAPIKey, "X-Api-Key", "SENTINEL_V03_CRED_VALUE"},
		{domain.CredTypeBearer, "", "Bearer SENTINEL_V03_CRED_VALUE"},
		{domain.CredTypeBasic, "", "Basic "},
	} {
		t.Run(string(tc.typ), func(t *testing.T) {
			uc, _, audit := newUC(t)
			meta, err := uc.Create(context.Background(), CreateInput{Name: "c", Type: tc.typ, HeaderName: tc.header, Secret: "SENTINEL_V03_CRED_VALUE"})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			resolved, err := uc.Resolve(context.Background(), meta.ID, "1.1.1.1", "")
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if tc.typ == domain.CredTypeAPIKey && (resolved.HeaderName != "X-Api-Key" || resolved.HeaderValue != tc.wantHead) {
				t.Fatalf("api_key resolve = %+v", resolved)
			}
			if tc.typ == domain.CredTypeBearer && resolved.HeaderValue != tc.wantHead {
				t.Fatalf("bearer resolve = %+v", resolved)
			}
			if tc.typ == domain.CredTypeBasic && resolved.HeaderValue[:len("Basic ")] != "Basic " {
				t.Fatalf("basic resolve = %+v", resolved)
			}
			if resolved.Version != 1 {
				t.Fatalf("version = %d, want 1", resolved.Version)
			}
			if n := len(audit.actions("credential.created")); n != 1 {
				t.Fatalf("credential.created = %d", n)
			}
			// Metadata never contains the plaintext.
			if meta.HeaderName == "SENTINEL_V03_CRED_VALUE" {
				t.Fatal("metadata leaked plaintext")
			}
		})
	}
}

func TestRotateInvalidatesOldVersion(t *testing.T) {
	uc, repo, _ := newUC(t)
	meta, _ := uc.Create(context.Background(), CreateInput{Name: "c", Type: domain.CredTypeBearer, Secret: "old"})
	// Rotate to a new secret.
	if _, err := uc.Rotate(context.Background(), meta.ID, "new", "1.1.1.1", ""); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	resolved, err := uc.Resolve(context.Background(), meta.ID, "1.1.1.1", "")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.HeaderValue != "Bearer new" || resolved.Version != 2 {
		t.Fatalf("resolved = %+v", resolved)
	}
	// Version 1 ciphertext still exists at rest but is no longer active.
	if len(repo.versions[meta.ID]) != 2 {
		t.Fatalf("versions = %d, want 2", len(repo.versions[meta.ID]))
	}
}

func TestDisabledAndTamperedFailClosed(t *testing.T) {
	uc, repo, audit := newUC(t)
	meta, _ := uc.Create(context.Background(), CreateInput{Name: "c", Type: domain.CredTypeBearer, Secret: "x"})
	// Disable -> CREDENTIAL_UNAVAILABLE.
	if _, err := uc.SetStatus(context.Background(), meta.ID, false, "", ""); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	_, err := uc.Resolve(context.Background(), meta.ID, "", "")
	if !domain.HasCode(err, domain.CodeCredentialUnavailable) {
		t.Fatalf("disabled resolve err = %v, want CREDENTIAL_UNAVAILABLE", err)
	}
	// Re-enable, then tamper the ciphertext (AAD mismatch).
	if _, err := uc.SetStatus(context.Background(), meta.ID, true, "", ""); err != nil {
		t.Fatalf("SetStatus true: %v", err)
	}
	vers := repo.versions[meta.ID]
	vers[0].Ciphertext[0] ^= 0xff
	repo.versions[meta.ID] = vers
	_, err = uc.Resolve(context.Background(), meta.ID, "", "")
	if !domain.HasCode(err, domain.CodeCredentialUnavailable) {
		t.Fatalf("tampered resolve err = %v, want CREDENTIAL_UNAVAILABLE", err)
	}
	if len(audit.actions("credential.runtime_failed")) < 2 {
		t.Fatalf("expected runtime_failed audits, got %d", len(audit.actions("credential.runtime_failed")))
	}
}

func TestDeleteReferenceInUse(t *testing.T) {
	uc, repo, audit := newUC(t)
	meta, _ := uc.Create(context.Background(), CreateInput{Name: "c", Type: domain.CredTypeBearer, Secret: "x"})
	repo.refs = []ports.Reference{{Kind: "api_service", ID: "svc-1", Name: "svc"}}
	err := uc.Delete(context.Background(), meta.ID, "", "")
	if !domain.HasCode(err, domain.CodeReferenceInUse) {
		t.Fatalf("err = %v, want REFERENCE_IN_USE", err)
	}
	if len(audit.actions("credential.delete_denied")) != 1 {
		t.Fatal("expected credential.delete_denied audit")
	}
	// Removing the reference allows deletion.
	repo.refs = nil
	if err := uc.Delete(context.Background(), meta.ID, "", ""); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}
