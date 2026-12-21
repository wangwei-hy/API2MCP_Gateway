// MCP Server 管理用例（REQ-0209，module-interfaces-v0.2.md §5）。
// Endpoint 冲突、关联规则与按 Server 名称唯一均在应用层判定；仓储只做持久化。
package servermgmt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sort"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Reserved paths that a Server Endpoint must not occupy (domain-model-v0.2 §10).
var reservedPaths = []string{"/healthz", "/api/v1", "/ui", "/assets", "/mcp"}

// ServerCreateInput is the Server creation request (REQ-0209 FR-0209-1).
type ServerCreateInput struct {
	Name     string
	Endpoint string
}

// ServerUpdateInput replaces the editable Server metadata.
type ServerUpdateInput struct {
	ID       string
	Name     string
	Endpoint string
}

// ClientConfig is the credential-free connection instructions for one Server
// (NFR-0209-3, AC-0209-6).
type ClientConfig struct {
	ServerID        string `json:"server_id"`
	ServerName      string `json:"server_name"`
	Endpoint        string `json:"endpoint"`
	Transport       string `json:"transport"`
	ProtocolVersion string `json:"protocol_version"`
	ExampleConfig   string `json:"example_config"`
}

// ServerMgmtUseCase manages MCP Servers and their Tool associations (REQ-0209).
type ServerMgmtUseCase interface {
	Create(ctx context.Context, in ServerCreateInput) (*domain.McpServer, error)
	Get(ctx context.Context, id string) (*domain.McpServer, error)
	List(ctx context.Context, p ports.Page) ([]domain.McpServer, int, error)
	Update(ctx context.Context, in ServerUpdateInput) error
	Enable(ctx context.Context, id string) error
	Disable(ctx context.Context, id string) error
	Delete(ctx context.Context, id string) error
	Associate(ctx context.Context, serverID, toolID string) error
	ExistsNameInServer(ctx context.Context, serverID, name string) (bool, error)
	ClientConfig(ctx context.Context, serverID string) (ClientConfig, error)
}

// UseCase implements ServerMgmtUseCase over the repository bundle.
type UseCase struct {
	repos ports.Repositories
	opLog ports.OperationEventSink
	newID func() (string, error)
	now   func() time.Time
}

// Option customizes a server management UseCase.
type Option func(*UseCase)

// WithOperationLog injects the v0.2 management operation log sink
// (log-fields-v0.2.md §5, CR-V02-0011). A nil sink disables the log; a write
// failure degrades and never fails the Server management operation.
func WithOperationLog(sink ports.OperationEventSink) Option {
	return func(u *UseCase) {
		u.opLog = sink
	}
}

var _ ServerMgmtUseCase = (*UseCase)(nil)

// NewUseCase wires the Server management use case.
func NewUseCase(repos ports.Repositories, opts ...Option) (*UseCase, error) {
	if repos.Servers == nil || repos.Tools == nil {
		return nil, internalError("server management repositories are incomplete")
	}
	u := &UseCase{
		repos: repos,
		newID: generateID,
		now:   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(u)
		}
	}
	return u, nil
}

func (u *UseCase) Create(ctx context.Context, in ServerCreateInput) (*domain.McpServer, error) {
	if u == nil {
		return nil, internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	// Server names are globally unique (mcp_servers.name unique).
	if name == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "name", "server name is required")
	}
	endpoint, err := validateEndpoint(in.Endpoint)
	if err != nil {
		return nil, err
	}
	exists, err := u.repos.Servers.ExistsByEndpoint(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeEndpointConflict, "endpoint already exists")
	}
	id, err := u.newID()
	if err != nil {
		return nil, internalError("cannot generate server id")
	}
	now := u.now()
	server := &domain.McpServer{
		ID:        id,
		Name:      name,
		Endpoint:  endpoint,
		Transport: "streamable_http",
		Enabled:   true,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := u.repos.Servers.Create(ctx, server); err != nil {
		return nil, err
	}
	return server, nil
}

func (u *UseCase) Get(ctx context.Context, id string) (*domain.McpServer, error) {
	if u == nil {
		return nil, internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	if strings.TrimSpace(id) == "" {
		return nil, fieldError(domain.CodeInvalidArguments, "id", "server id is required")
	}
	server, err := u.repos.Servers.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
	}
	return server, nil
}

func (u *UseCase) List(ctx context.Context, p ports.Page) ([]domain.McpServer, int, error) {
	if u == nil {
		return nil, 0, internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	return u.repos.Servers.List(ctx, normalizePage(p))
}

func (u *UseCase) Update(ctx context.Context, in ServerUpdateInput) error {
	if u == nil {
		return internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(in.ID) == "" {
		return fieldError(domain.CodeInvalidArguments, "id", "server id is required")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return fieldError(domain.CodeInvalidArguments, "name", "server name is required")
	}
	endpoint, err := validateEndpoint(in.Endpoint)
	if err != nil {
		return err
	}
	server, err := u.repos.Servers.Get(ctx, in.ID)
	if err != nil {
		return err
	}
	if server == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
	}
	if endpoint != server.Endpoint {
		exists, err := u.repos.Servers.ExistsByEndpoint(ctx, endpoint)
		if err != nil {
			return err
		}
		if exists {
			return domain.NewError(domain.CategoryValidation, domain.CodeEndpointConflict, "endpoint already exists")
		}
	}
	updated := *server
	updated.Name = name
	updated.Endpoint = endpoint
	updated.UpdatedAt = u.now()
	return u.repos.Servers.Update(ctx, &updated)
}

func (u *UseCase) setEnabled(ctx context.Context, id string, enabled bool) error {
	if u == nil {
		return internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	server, err := u.repos.Servers.Get(ctx, id)
	if err != nil {
		return err
	}
	if server == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
	}
	if server.Enabled == enabled {
		return nil
	}
	updated := *server
	updated.Enabled = enabled
	updated.UpdatedAt = u.now()
	if err := u.repos.Servers.Update(ctx, &updated); err != nil {
		return err
	}
	u.logOperation(ctx, domain.OperationEvent{
		Operation:    domain.OperationServerStatusChanged,
		ResourceKind: "mcp_server",
		ResourceID:   server.ID,
		ResourceName: updated.Name,
		StatusFrom:   enabledStatus(server.Enabled),
		StatusTo:     enabledStatus(enabled),
	})
	return nil
}

func enabledStatus(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

// logOperation writes one management operation log record; a nil sink or a
// degraded write never fails the Server management operation.
func (u *UseCase) logOperation(ctx context.Context, e domain.OperationEvent) {
	if u == nil || u.opLog == nil {
		return
	}
	_ = u.opLog.EmitOperation(ctx, e)
}

func (u *UseCase) Enable(ctx context.Context, id string) error  { return u.setEnabled(ctx, id, true) }
func (u *UseCase) Disable(ctx context.Context, id string) error { return u.setEnabled(ctx, id, false) }

// Delete refuses while the Server still has Tool associations (FR-0209 / AC-0210-4).
func (u *UseCase) Delete(ctx context.Context, id string) error {
	if u == nil {
		return internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	server, err := u.repos.Servers.Get(ctx, id)
	if err != nil {
		return err
	}
	if server == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
	}
	assocs, err := u.repos.Servers.Associations(ctx, id)
	if err != nil {
		return err
	}
	if len(assocs) > 0 {
		details := make([]domain.FieldDetail, 0, len(assocs))
		refs := make([]domain.OperationReference, 0, len(assocs))
		for _, a := range assocs {
			details = append(details, domain.FieldDetail{Field: "tool_association", Reason: a.ToolID})
			refs = append(refs, domain.OperationReference{Kind: "tool_association", ID: a.ToolID})
		}
		u.logOperation(ctx, domain.OperationEvent{
			Operation:    domain.OperationDeleteRejected,
			ResourceKind: "mcp_server",
			ResourceID:   server.ID,
			ResourceName: server.Name,
			References:   refs,
		})
		e := domain.NewError(domain.CategoryValidation, domain.CodeReferenceInUse, "server has tool associations and cannot be deleted")
		e.Details = details
		return e
	}
	return u.repos.Servers.Delete(ctx, id)
}

// Associate links a Published Tool to a Server. It enforces the Tool state and
// per-Server Tool name uniqueness in the application layer (FR-0209-3/5,
// A2-ARCH-02). A Disabled/未发布 Tool and a name conflict are rejected.
func (u *UseCase) Associate(ctx context.Context, serverID, toolID string) error {
	if u == nil {
		return internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	server, err := u.repos.Servers.Get(ctx, serverID)
	if err != nil {
		return err
	}
	if server == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
	}
	draft, err := u.repos.Tools.GetDraft(ctx, toolID)
	if err != nil {
		return err
	}
	if draft == nil {
		return domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "tool draft not found")
	}
	if draft.Status != domain.ToolStatusPublished {
		return domain.NewError(domain.CategoryValidation, domain.CodeToolNotPublished, "tool must be published before associating with a server")
	}
	assocs, err := u.repos.Servers.Associations(ctx, serverID)
	if err != nil {
		return err
	}
	for _, a := range assocs {
		if a.ToolID == toolID {
			return nil // idempotent re-association
		}
	}
	conflict, err := u.ExistsNameInServer(ctx, serverID, draft.Name)
	if err != nil {
		return err
	}
	if conflict {
		e := domain.NewError(domain.CategoryValidation, domain.CodeNameConflict, "a tool with this name is already associated with the server")
		e.Details = []domain.FieldDetail{{Field: "name", Reason: draft.Name}}
		return e
	}
	return u.repos.Servers.Associate(ctx, serverID, toolID)
}

// ExistsNameInServer reports whether another Tool with name is already
// associated with serverID; the application layer turns this into NAME_CONFLICT.
func (u *UseCase) ExistsNameInServer(ctx context.Context, serverID, name string) (bool, error) {
	if u == nil {
		return false, internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	assocs, err := u.repos.Servers.Associations(ctx, serverID)
	if err != nil {
		return false, err
	}
	names := make([]string, 0, len(assocs))
	for _, a := range assocs {
		draft, err := u.repos.Tools.GetDraft(ctx, a.ToolID)
		if err != nil {
			return false, err
		}
		if draft == nil {
			continue
		}
		names = append(names, draft.Name)
	}
	sort.Strings(names)
	for _, n := range names {
		if n == name {
			return true, nil
		}
	}
	return false, nil
}

// ClientConfig returns credential-free connection instructions for one Server
// (AC-0209-6, NFR-0209-3).
func (u *UseCase) ClientConfig(ctx context.Context, serverID string) (ClientConfig, error) {
	if u == nil {
		return ClientConfig{}, internalError("server management use case is not initialized")
	}
	ctx = normalize(ctx)
	server, err := u.repos.Servers.Get(ctx, serverID)
	if err != nil {
		return ClientConfig{}, err
	}
	if server == nil {
		return ClientConfig{}, domain.NewError(domain.CategoryValidation, domain.CodeNotFound, "server not found")
	}
	example := `{"mcpServers":{"` + server.Name + `":{"type":"streamable-http","url":"http://127.0.0.1:8080` + server.Endpoint + `"}}}`
	return ClientConfig{
		ServerID:        server.ID,
		ServerName:      server.Name,
		Endpoint:        server.Endpoint,
		Transport:       server.Transport,
		ProtocolVersion: "2025-06-18",
		ExampleConfig:   example,
	}, nil
}

func validateEndpoint(raw string) (string, error) {
	endpoint := strings.TrimSpace(raw)
	if endpoint == "" || !strings.HasPrefix(endpoint, "/") || strings.Contains(endpoint, "..") ||
		strings.ContainsAny(endpoint, " ?#") || strings.Contains(endpoint, "//") {
		return "", fieldError(domain.CodeInvalidArguments, "endpoint", "endpoint must be an absolute path without query or fragments")
	}
	endpoint = strings.TrimRight(endpoint, "/")
	if endpoint == "" {
		return "", fieldError(domain.CodeInvalidArguments, "endpoint", "endpoint must be an absolute path")
	}
	// /mcp is the mount prefix: Server Endpoints are /mcp/{server-path}
	// (ADR-0014). Only equality with a reserved path conflicts; a sub-path
	// under /mcp is the normal Server case.
	for _, reserved := range reservedPaths {
		if endpoint == reserved {
			return "", domain.NewError(domain.CategoryValidation, domain.CodeEndpointConflict, "endpoint conflicts with a reserved path")
		}
		if reserved != "/mcp" && strings.HasPrefix(endpoint, reserved+"/") {
			return "", domain.NewError(domain.CategoryValidation, domain.CodeEndpointConflict, "endpoint conflicts with a reserved path")
		}
	}
	return endpoint, nil
}

func generateID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func normalizePage(p ports.Page) ports.Page {
	if p.Limit <= 0 {
		p.Limit = 50
	}
	if p.Limit > 200 {
		p.Limit = 200
	}
	if p.Offset < 0 {
		p.Offset = 0
	}
	return p
}

func fieldError(code, field, reason string) *domain.GatewayError {
	err := domain.NewError(domain.CategoryValidation, code, reason)
	err.Details = []domain.FieldDetail{{Field: field, Reason: reason}}
	return err
}

func internalError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, message)
}

func normalize(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
