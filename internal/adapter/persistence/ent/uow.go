// UnitOfWork and shared persistence-adapter helpers.
package ent

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

const (
	defaultPageLimit = 50
	maxPageLimit     = 200
)

// dbClient groups the generated entity clients used by the repositories.
// Both *generated.Client and the client returned by *generated.Tx.Client()
// provide the same entity clients, so the same repository implementations
// work outside and inside a UnitOfWork transaction.
type dbClient struct {
	apiService           *generated.ApiServiceClient
	specVersion          *generated.SpecVersionClient
	operation            *generated.OperationClient
	toolDraft            *generated.ToolDraftClient
	parameterMapping     *generated.ParameterMappingClient
	outputMapping        *generated.OutputMappingClient
	publishedToolVersion *generated.PublishedToolVersionClient
	mcpServer            *generated.McpServerClient
	association          *generated.ServerToolAssociationClient
	auditEvent           *generated.AuditEventClient

	// v0.3 entity clients (T-V03-08/T-V03-10/T-V03-11).
	adminUser         *generated.AdminUserClient
	adminSession      *generated.AdminSessionClient
	role              *generated.RoleClient
	permission        *generated.PermissionClient
	roleBinding       *generated.RoleBindingClient
	clientIdentity    *generated.ClientIdentityClient
	clientRoleBinding *generated.ClientRoleBindingClient
	clientAPIKey      *generated.ClientApiKeyClient
	clientJWTMapping  *generated.ClientJwtIdentityMappingClient
	toolPolicy        *generated.ToolPolicyClient
	credential        *generated.CredentialClient
	credentialVersion *generated.CredentialVersionClient
}

func dbClientFromGenerated(client *generated.Client) dbClient {
	if client == nil {
		return dbClient{}
	}
	return dbClient{
		apiService:           client.ApiService,
		specVersion:          client.SpecVersion,
		operation:            client.Operation,
		toolDraft:            client.ToolDraft,
		parameterMapping:     client.ParameterMapping,
		outputMapping:        client.OutputMapping,
		publishedToolVersion: client.PublishedToolVersion,
		mcpServer:            client.McpServer,
		association:          client.ServerToolAssociation,
		auditEvent:           client.AuditEvent,
		adminUser:            client.AdminUser,
		adminSession:         client.AdminSession,
		role:                 client.Role,
		permission:           client.Permission,
		roleBinding:          client.RoleBinding,
		clientIdentity:       client.ClientIdentity,
		clientRoleBinding:    client.ClientRoleBinding,
		clientAPIKey:         client.ClientApiKey,
		clientJWTMapping:     client.ClientJwtIdentityMapping,
		toolPolicy:           client.ToolPolicy,
		credential:           client.Credential,
		credentialVersion:    client.CredentialVersion,
	}
}

// err reports whether the database client was configured. A nil client is
// reported as DATABASE_UNAVAILABLE; the adapter never falls back to an
// in-memory store (NFR-0210-3/AC-0210-6).
func (db dbClient) err() error {
	if db.apiService == nil || db.specVersion == nil || db.operation == nil ||
		db.toolDraft == nil || db.parameterMapping == nil || db.outputMapping == nil ||
		db.publishedToolVersion == nil || db.mcpServer == nil || db.association == nil ||
		db.auditEvent == nil {
		return newDatabaseUnavailableError()
	}
	return nil
}

// auditErr reports whether the audit repository client was configured. Audit
// is an insert-only concern, so it is checked separately from err() (which is
// shared by the v0.2 repository bundle).
func (db dbClient) auditErr() error {
	if db.auditEvent == nil {
		return newDatabaseUnavailableError()
	}
	return nil
}

// NewRepositories returns the non-transactional repository bundle backed by
// client. A nil client yields repositories that return DATABASE_UNAVAILABLE.
func NewRepositories(client *generated.Client) ports.Repositories {
	return repositoriesFromDB(dbClientFromGenerated(client))
}

func repositoriesFromDB(db dbClient) ports.Repositories {
	return ports.Repositories{
		Services:              &apiServiceRepository{db: db},
		Specs:                 &specVersionRepository{db: db},
		Operations:            &operationRepository{db: db},
		Tools:                 &toolRepository{db: db},
		ParameterMappings:     &parameterMappingRepository{db: db},
		OutputMappings:        &outputMappingRepository{db: db},
		Servers:               &mcpServerRepository{db: db},
		AuditEvents:           &auditEventRepository{db: db},
		AdminUsers:            &adminUserRepository{db: db},
		AdminSessions:         &adminSessionRepository{db: db},
		Roles:                 &roleRepository{db: db},
		Clients:               &clientRepository{db: db},
		ClientAPIKeys:         &clientApiKeyRepository{db: db},
		ClientJWTIdentityMaps: &clientJwtIdentityMappingRepository{db: db},
		ToolPolicies:          &toolPolicyRepository{db: db},
		Credentials:           &credentialRepository{db: db},
	}
}

// transactionHandle abstracts a single database transaction so Within's
// commit/rollback control flow is deterministic and testable without a live
// PostgreSQL instance.
type transactionHandle interface {
	repos() ports.Repositories
	commit() error
	rollback() error
}

type entTxHandle struct {
	tx *generated.Tx
}

func (h *entTxHandle) repos() ports.Repositories {
	return NewRepositories(h.tx.Client())
}

func (h *entTxHandle) commit() error {
	return h.tx.Commit()
}

func (h *entTxHandle) rollback() error {
	return h.tx.Rollback()
}

// UnitOfWork implements ports.UnitOfWork with Ent transactions.
type UnitOfWork struct {
	client *generated.Client
	begin  func(context.Context) (transactionHandle, error)
}

// Repos returns the transaction-free repository bundle (ports.RepositoryProvider,
// CR-V02-0007). Single-row management reads use it outside a transaction; the
// bundle shares the same client, so reads observe committed data only.
func (u *UnitOfWork) Repos() ports.Repositories {
	if u == nil {
		return ports.Repositories{}
	}
	return NewRepositories(u.client)
}

// NewUnitOfWork creates the Ent-backed UnitOfWork. The composition root is
// the only production caller (module-interfaces-v0.2 §1.2).
func NewUnitOfWork(client *generated.Client) *UnitOfWork {
	return &UnitOfWork{
		client: client,
		begin: func(ctx context.Context) (transactionHandle, error) {
			if client == nil {
				return nil, newDatabaseUnavailableError()
			}
			tx, err := client.Tx(ctx)
			if err != nil {
				return nil, err
			}
			return &entTxHandle{tx: tx}, nil
		},
	}
}

// Within runs fn inside one transaction. Any fn error rolls back and is
// returned unchanged; any commit error rolls back and is mapped to a safe
// persistence error. A panic still triggers a best-effort rollback before
// propagating.
func (u *UnitOfWork) Within(ctx context.Context, fn func(repos ports.Repositories) error) error {
	ctx = normalizeContext(ctx)
	if u == nil || u.begin == nil {
		return newDatabaseUnavailableError()
	}
	if fn == nil {
		return invalidArgumentError("unit of work callback is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	handle, err := u.begin(ctx)
	if err != nil {
		return mapPersistenceError(err)
	}
	if handle == nil {
		return newDatabaseUnavailableError()
	}

	done := false
	defer func() {
		if !done {
			_ = handle.rollback()
		}
	}()

	repos := handle.repos()
	if err := fn(repos); err != nil {
		done = true
		if rbErr := handle.rollback(); rbErr != nil {
			return errors.Join(err, mapPersistenceError(rbErr))
		}
		return err
	}
	if err := handle.commit(); err != nil {
		done = true
		_ = handle.rollback()
		return mapPersistenceError(err)
	}
	done = true
	return nil
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func pageBounds(p ports.Page) (offset, limit int) {
	offset = p.Offset
	if offset < 0 {
		offset = 0
	}
	limit = p.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}
	return offset, limit
}

func newDatabaseUnavailableError() *domain.GatewayError {
	return domain.NewError(
		domain.CategoryInternal,
		domain.CodeDatabaseUnavailable,
		"database unavailable; verify database connectivity and retry",
	)
}

func newNotFoundError() *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "resource not found")
}

func invalidArgumentError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryValidation, domain.CodeInvalidArguments, message)
}

// mapPersistenceError converts raw persistence errors into outward-safe
// errors. Context cancellation/deadline errors are preserved, Ent validation
// and unique constraint errors are returned as-is (business codes such as
// NAME_CONFLICT are decided in the application layer), missing rows become
// NOT_FOUND, and connectivity failures become DATABASE_UNAVAILABLE without
// leaking driver details or credentials.
func mapPersistenceError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) {
		return err
	}
	if generated.IsNotFound(err) || errors.Is(err, sql.ErrNoRows) {
		return newNotFoundError()
	}
	if generated.IsConstraintError(err) || generated.IsValidationError(err) || generated.IsNotSingular(err) {
		return err
	}
	if isDatabaseUnavailableError(err) {
		return newDatabaseUnavailableError()
	}
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, "persistence operation failed")
}

func isDatabaseUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) {
		return true
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"connection refused",
		"connection reset",
		"connection timed out",
		"connection attempt failed",
		"connection already closed",
		"broken pipe",
		"bad connection",
		"driver: bad connection",
		"i/o timeout",
		"no such host",
		"server closed",
		"server has gone away",
		"database is closed",
		"failed to connect",
		"dial tcp",
		"network is unreachable",
		"unexpected eof",
		"connectex",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func newRepoID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate persistence id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func nowUTC() time.Time {
	return time.Now().UTC()
}
