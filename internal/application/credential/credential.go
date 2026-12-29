// Package credential 实现上游凭证管理：三类凭证的加密存储、轮换、启停、删除
// 引用检查与运行期解析注入（REQ-0303、ADR-0025、CR-V03-0001、
// DD-v0.3.md §3.4、T-V03-11）。
//
// 冻结语义：
//   - 类型 api_key（自定义 header）/ basic（Authorization: Basic）/ bearer
//     （Authorization: Bearer），create 后不可变；
//   - 密文为 AES-256-GCM + 96-bit nonce + AAD "id:version:type"，通过
//     ports.CredentialCipher（T-V03-05 的 crypto.Cipher）实现；
//   - 轮换：写新版本并原子切换 active_version；旧版本立即不可用；
//   - 禁用/解密失败/AAD 不匹配/版本不存在一律 CREDENTIAL_UNAVAILABLE，绝不
//     回退明文或旧版本；
//   - 删除前检查 Service 引用，命中返回 409 REFERENCE_IN_USE；
//   - 读取 API 元数据不含明文与密文。
//
// 本包只依赖 internal/domain、internal/application/ports 与标准库。

package credential

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Errors returned by the use case.
var (
	// ErrNilRepositories reports an incomplete repository bundle.
	ErrNilRepositories = errors.New("credential: repositories are required")
	// ErrNilCipher reports a missing credential cipher.
	ErrNilCipher = errors.New("credential: credential cipher is required")
)

// Cipher is the encrypt/decrypt surface the use case needs. It is satisfied by
// platform/crypto.Cipher.
type Cipher interface {
	Encrypt(plaintext, aad []byte) (ciphertext []byte, nonce []byte, err error)
	Decrypt(ciphertext, nonce, aad []byte) ([]byte, error)
}

// Options configures the use case.
type Options struct {
	Repository ports.Repositories
	Cipher     Cipher
	Audit      ports.AuditWriter
	Clock      ports.Clock
}

// UseCase implements credential management and runtime resolution.
type UseCase struct {
	repos  ports.Repositories
	cipher Cipher
	audit  ports.AuditWriter
	clock  ports.Clock
}

// New validates options and builds the use case.
func New(opts Options) (*UseCase, error) {
	if opts.Repository.Credentials == nil {
		return nil, ErrNilRepositories
	}
	if opts.Cipher == nil {
		return nil, ErrNilCipher
	}
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	return &UseCase{repos: opts.Repository, cipher: opts.Cipher, audit: opts.Audit, clock: opts.Clock}, nil
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// CreateInput describes one credential creation.
type CreateInput struct {
	Name          string
	Type          domain.CredentialType
	HeaderName    string
	Secret        string
	SourceIP      string
	CorrelationID string
}

// Metadata is the redacted credential view returned by the read API.
type Metadata struct {
	ID            string
	Name          string
	Type          domain.CredentialType
	HeaderName    string
	Status        domain.CredentialStatus
	ActiveVersion int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
	LastUsedAt    time.Time
}

func metadataOf(c domain.Credential) Metadata {
	return Metadata{
		ID: c.ID, Name: c.Name, Type: c.Type, HeaderName: c.HeaderName,
		Status: c.Status, ActiveVersion: c.ActiveVersion,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, LastUsedAt: c.LastUsedAt,
	}
}

// Create stores a new credential and its first encrypted version.
func (u *UseCase) Create(ctx context.Context, in CreateInput) (*Metadata, error) {
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Secret) == "" {
		return nil, invalidArgumentsError("credential name and secret are required")
	}
	if !in.Type.Valid() {
		return nil, invalidArgumentsError("credential type must be api_key, basic or bearer")
	}
	if in.Type == domain.CredTypeAPIKey && strings.TrimSpace(in.HeaderName) == "" {
		return nil, invalidArgumentsError("api_key credential requires a header name")
	}
	header := in.HeaderName
	if in.Type != domain.CredTypeAPIKey {
		header = "Authorization"
	}
	now := u.clock.Now().UTC()
	id, err := newID()
	if err != nil {
		return nil, err
	}
	cred := &domain.Credential{
		ID:            id,
		Name:          in.Name,
		Type:          in.Type,
		HeaderName:    header,
		Status:        domain.CredentialStatusActive,
		ActiveVersion: 1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := cred.Validate(); err != nil {
		return nil, err
	}
	if err := u.repos.Credentials.Create(ctx, cred); err != nil {
		return nil, err
	}
	if err := u.writeVersion(ctx, *cred, 1, in.Secret); err != nil {
		return nil, err
	}
	u.auditAction(ctx, in.SourceIP, in.CorrelationID, "credential.created", cred.ID, "")
	return &Metadata{ID: cred.ID, Name: cred.Name, Type: cred.Type, HeaderName: cred.HeaderName,
		Status: cred.Status, ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}, nil
}

// Rotate writes a new encrypted version and atomically switches active_version.
func (u *UseCase) Rotate(ctx context.Context, id, secret, sourceIP, correlationID string) (*Metadata, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, invalidArgumentsError("credential secret is required")
	}
	cred, err := u.repos.Credentials.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	next := cred.ActiveVersion + 1
	if err := u.writeVersion(ctx, *cred, next, secret); err != nil {
		return nil, err
	}
	cred.ActiveVersion = next
	cred.UpdatedAt = u.clock.Now().UTC()
	if err := u.repos.Credentials.Update(ctx, cred); err != nil {
		return nil, err
	}
	u.auditAction(ctx, sourceIP, correlationID, "credential.rotated", cred.ID, "")
	m := metadataOf(*cred)
	return &m, nil
}

// SetStatus enables or disables a credential.
func (u *UseCase) SetStatus(ctx context.Context, id string, enable bool, sourceIP, correlationID string) (*Metadata, error) {
	cred, err := u.repos.Credentials.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if enable {
		cred.Status = domain.CredentialStatusActive
	} else {
		cred.Status = domain.CredentialStatusDisabled
	}
	cred.UpdatedAt = u.clock.Now().UTC()
	if err := u.repos.Credentials.Update(ctx, cred); err != nil {
		return nil, err
	}
	action := "credential.disabled"
	if enable {
		action = "credential.enabled"
	}
	u.auditAction(ctx, sourceIP, correlationID, action, cred.ID, "")
	m := metadataOf(*cred)
	return &m, nil
}

// Delete removes a credential after the reference check.
func (u *UseCase) Delete(ctx context.Context, id, sourceIP, correlationID string) error {
	refs, err := u.repos.Credentials.References(ctx, id)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		u.auditAction(ctx, sourceIP, correlationID, "credential.delete_denied", id, "REFERENCE_IN_USE")
		return domain.NewError(domain.CategoryValidation, domain.CodeReferenceInUse,
			"credential is referenced by an api service")
	}
	if err := u.repos.Credentials.Delete(ctx, id); err != nil {
		return err
	}
	u.auditAction(ctx, sourceIP, correlationID, "credential.deleted", id, "")
	return nil
}

// List returns redacted metadata only.
func (u *UseCase) List(ctx context.Context, p ports.Page) ([]Metadata, int, error) {
	rows, total, err := u.repos.Credentials.List(ctx, p)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Metadata, 0, len(rows))
	for _, c := range rows {
		out = append(out, metadataOf(c))
	}
	return out, total, nil
}

// Get returns redacted metadata only.
func (u *UseCase) Get(ctx context.Context, id string) (*Metadata, error) {
	c, err := u.repos.Credentials.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	m := metadataOf(*c)
	return &m, nil
}

// Resolved is the runtime injection value for one credential.
type Resolved struct {
	HeaderName  string
	HeaderValue string
	// CredentialID / Version are recorded on execution logs; never the value.
	CredentialID string
	Version      int64
}

// Injection returns the ports-level credential for one execution request.
func (r *Resolved) Injection() *ports.CredentialInjection {
	if r == nil {
		return nil
	}
	return &ports.CredentialInjection{
		HeaderName:   r.HeaderName,
		HeaderValue:  r.HeaderValue,
		CredentialID: r.CredentialID,
		Version:      r.Version,
	}
}

// Resolve returns the runtime injection value for one credential. It satisfies
// toolcall.CredentialResolver so the use case can be injected directly into the
// runtime.
func (u *UseCase) Resolve(ctx context.Context, credentialID, sourceIP, correlationID string) (*ports.CredentialInjection, error) {
	resolved, err := u.resolve(ctx, credentialID, sourceIP, correlationID)
	if err != nil {
		return nil, err
	}
	return resolved.Injection(), nil
}

// Resolve decrypts the active version of a credential for injection. A disabled
// credential, missing version or AAD/decryption failure returns
// CREDENTIAL_UNAVAILABLE (fail-closed).
func (u *UseCase) resolve(ctx context.Context, credentialID string, sourceIP, correlationID string) (*Resolved, error) {
	if credentialID == "" {
		return nil, nil
	}
	cred, err := u.repos.Credentials.Get(ctx, credentialID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			u.auditAction(ctx, sourceIP, correlationID, "credential.runtime_failed", credentialID, "CREDENTIAL_UNAVAILABLE")
			return nil, credentialUnavailableError()
		}
		return nil, err
	}
	if cred.Status != domain.CredentialStatusActive {
		u.auditAction(ctx, sourceIP, correlationID, "credential.runtime_failed", credentialID, "CREDENTIAL_UNAVAILABLE")
		return nil, credentialUnavailableError()
	}
	version, err := u.repos.Credentials.GetActiveVersion(ctx, credentialID)
	if err != nil {
		u.auditAction(ctx, sourceIP, correlationID, "credential.runtime_failed", credentialID, "CREDENTIAL_UNAVAILABLE")
		return nil, credentialUnavailableError()
	}
	aad := domain.CredentialAAD(cred.ID, version.Version, cred.Type)
	plaintext, err := u.cipher.Decrypt(version.Ciphertext, version.Nonce, aad)
	if err != nil || len(plaintext) == 0 {
		u.auditAction(ctx, sourceIP, correlationID, "credential.runtime_failed", credentialID, "CREDENTIAL_UNAVAILABLE")
		return nil, credentialUnavailableError()
	}
	return &Resolved{
		HeaderName:   cred.HeaderName,
		HeaderValue:  headerValue(cred.Type, plaintext),
		CredentialID: cred.ID,
		Version:      version.Version,
	}, nil
}

// headerValue renders the full header value for the credential type.
func headerValue(t domain.CredentialType, secret []byte) string {
	switch t {
	case domain.CredTypeBearer:
		return "Bearer " + string(secret)
	case domain.CredTypeBasic:
		// The stored secret is the already-encoded "user:password" pair, or a
		// raw pair that we base64-encode here.
		s := string(secret)
		if isBase64(s) {
			return "Basic " + s
		}
		return "Basic " + base64.StdEncoding.EncodeToString(secret)
	default:
		return string(secret)
	}
}

func isBase64(s string) bool {
	if s == "" {
		return false
	}
	if _, err := base64.StdEncoding.DecodeString(s); err != nil {
		return false
	}
	return true
}

func (u *UseCase) writeVersion(ctx context.Context, cred domain.Credential, version int64, secret string) error {
	aad := domain.CredentialAAD(cred.ID, version, cred.Type)
	ciphertext, nonce, err := u.cipher.Encrypt([]byte(secret), aad)
	if err != nil {
		return err
	}
	return u.repos.Credentials.CreateVersion(ctx, &domain.CredentialVersion{
		CredentialID: cred.ID,
		Version:      version,
		Ciphertext:   ciphertext,
		Nonce:        nonce,
		CreatedAt:    u.clock.Now().UTC(),
	})
}

func (u *UseCase) auditAction(ctx context.Context, sourceIP, correlationID, action, credentialID, reason string) {
	if u.audit == nil {
		return
	}
	id, err := newID()
	if err != nil {
		return
	}
	details := map[string]any{}
	if credentialID != "" {
		details["credential_id"] = credentialID
	}
	if reason != "" {
		details["reason_detail"] = reason
	}
	outcome := domain.AuditOutcomeSuccess
	if strings.HasSuffix(action, "_denied") || strings.HasSuffix(action, "_failed") {
		outcome = domain.AuditOutcomeDenied
	}
	ev := domain.AuditEvent{
		AuditID:       id,
		OccurredAt:    u.clock.Now().UTC(),
		ActorType:     domain.AuditActorSystem,
		ActorID:       "system",
		Action:        action,
		ResourceType:  domain.AuditResourceCredential,
		ResourceID:    credentialID,
		Outcome:       outcome,
		ReasonCode:    reason,
		SourceIP:      sourceIP,
		CorrelationID: correlationID,
		Details:       details,
	}
	_ = u.audit.WritePassive(ctx, &ev)
}

func credentialUnavailableError() *domain.GatewayError {
	return domain.NewError(domain.CategoryCredential, domain.CodeCredentialUnavailable, "upstream credential is unavailable")
}

func invalidArgumentsError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, message)
}

func newID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
