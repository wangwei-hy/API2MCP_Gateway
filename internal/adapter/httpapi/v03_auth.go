// v0.3 管理面认证、默认保护中间件与认证端点
// （admin-api-v0.3.md §1/§2，T-V03-15）。

package httpapi

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/adminauth"
	"github.com/api2mcp/gateway/internal/application/audit"
	"github.com/api2mcp/gateway/internal/application/clientauth"
	"github.com/api2mcp/gateway/internal/application/credential"
	"github.com/api2mcp/gateway/internal/application/policy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/rbac"
	"github.com/api2mcp/gateway/internal/application/service"
	"github.com/api2mcp/gateway/internal/domain"
)

// AdminAuthRoutes is the administrator authentication use case surface.
type AdminAuthRoutes interface {
	Login(ctx context.Context, in adminauth.LoginInput) (*adminauth.LoginResult, error)
	Logout(ctx context.Context, cred adminauth.RequestCredentials) error
	Authenticate(ctx context.Context, cred adminauth.RequestCredentials) (*adminauth.Principal, error)
	ChangePassword(ctx context.Context, p *adminauth.Principal, in adminauth.ChangePasswordInput) (*adminauth.Principal, error)
}

// RBACRoutes is the v0.3 RBAC management use case surface.
type RBACRoutes interface {
	EffectivePermissions(ctx context.Context, roleIDs []string) ([]string, error)
	RequirePermission(ctx context.Context, p rbac.Principal, permission string) error
	ListUsers(ctx context.Context, p rbac.Principal) ([]rbac.UserView, error)
	CreateUser(ctx context.Context, p rbac.Principal, in rbac.CreateUserInput) (*rbac.UserView, error)
	SetUserStatus(ctx context.Context, p rbac.Principal, in rbac.UserStatusInput) (*rbac.UserView, error)
	ResetPassword(ctx context.Context, p rbac.Principal, in rbac.ResetPasswordInput) error
	AssignRoles(ctx context.Context, p rbac.Principal, in rbac.AssignRolesInput) (*rbac.UserView, error)
	ListRoles(ctx context.Context, p rbac.Principal) ([]rbac.RoleView, error)
	CreateRole(ctx context.Context, p rbac.Principal, in rbac.CreateRoleInput) (*rbac.RoleView, error)
	UpdateRole(ctx context.Context, p rbac.Principal, in rbac.UpdateRoleInput) (*rbac.RoleView, error)
	DeleteRole(ctx context.Context, p rbac.Principal, roleID string) error
	Permissions(ctx context.Context, p rbac.Principal) (*rbac.PermissionCatalog, error)
	SetClientRoles(ctx context.Context, p rbac.Principal, in rbac.ClientRolesInput) ([]string, error)
}

// ClientAuthRoutes is the Client credential/runtime authentication use case.
type ClientAuthRoutes interface {
	Authenticate(ctx context.Context, cred clientauth.RequestCredentials) (*clientauth.Identity, error)
	ListClients(ctx context.Context, p portsPage) ([]clientauth.ManagedClient, int, error)
	GetClient(ctx context.Context, id string) (*clientauth.ManagedClient, error)
	CreateClient(ctx context.Context, name, actorID, sourceIP, correlationID string) (*clientauth.ManagedClient, error)
	UpdateClient(ctx context.Context, in clientauth.UpdateClientInput) (*clientauth.ManagedClient, error)
	DeleteClient(ctx context.Context, id, actorID, sourceIP, correlationID string) error
	ListAPIKeys(ctx context.Context, clientID string, p portsPage) ([]clientauth.APIKeyMetadata, int, error)
	CreateAPIKey(ctx context.Context, in clientauth.CreateAPIKeyInput) (*clientauth.APIKeySecret, error)
	RotateAPIKey(ctx context.Context, id, sourceIP, correlationID string) (*clientauth.APIKeySecret, error)
	SetAPIKeyStatus(ctx context.Context, id string, enable bool, sourceIP, correlationID string) error
	ListJWTMappings(ctx context.Context, p portsPage) ([]domain.ClientJwtIdentityMapping, int, error)
	GetJWTMapping(ctx context.Context, id string) (*domain.ClientJwtIdentityMapping, error)
	CreateJWTMapping(ctx context.Context, in clientauth.CreateJWTMappingInput) (*domain.ClientJwtIdentityMapping, error)
	UpdateJWTMapping(ctx context.Context, in clientauth.UpdateJWTMappingInput) (*domain.ClientJwtIdentityMapping, error)
	DeleteJWTMapping(ctx context.Context, id, actorID, sourceIP, correlationID string) error
}

// CredentialRoutes is the credential management use case surface.
type CredentialRoutes interface {
	List(ctx context.Context, p portsPage) ([]credential.Metadata, int, error)
	Get(ctx context.Context, id string) (*credential.Metadata, error)
	Create(ctx context.Context, in credential.CreateInput) (*credential.Metadata, error)
	Rotate(ctx context.Context, id, secret, sourceIP, correlationID string) (*credential.Metadata, error)
	SetStatus(ctx context.Context, id string, enable bool, sourceIP, correlationID string) (*credential.Metadata, error)
	Delete(ctx context.Context, id, sourceIP, correlationID string) error
}

// PolicyRoutes is the tool policy management surface.
type PolicyRoutes interface {
	GetPolicy(ctx context.Context, toolID string) (*domain.ToolPolicy, error)
	UpsertPolicy(ctx context.Context, actorID, toolID string, in policy.PolicyInput) (*domain.ToolPolicy, error)
}

// AuditRoutes is the audit read surface.
type AuditRoutes interface {
	List(ctx context.Context, q audit.SessionQuery, actorType domain.AuditActorType, actorID, correlationID string) ([]domain.AuditEvent, int, error)
}

// ServiceCredentialRoutes is the Service -> Credential binding surface.
type ServiceCredentialRoutes interface {
	BindCredential(ctx context.Context, in service.BindCredentialInput) (*domain.ApiService, error)
	UnbindCredential(ctx context.Context, serviceID string) (*domain.ApiService, error)
}

// portsPage aliases the repository page type.
type portsPage = ports.Page

type ctxKey int

const (
	ctxAdminPrincipal ctxKey = iota
	ctxRBACPrincipal
	ctxRequestCredentials
)

type routeEntry struct {
	method      string
	path        string
	permissions []string
	anyOf       []string
	public      bool
	authOnly    bool
	handler     http.HandlerFunc
}

func (a *API) addRoute(method, suffix string, entry routeEntry, handler http.HandlerFunc) {
	path := a.deps.BasePath + suffix
	entry.method = method
	entry.path = path
	entry.handler = handler
	a.routeList = append(a.routeList, entry)
	a.mux.HandleFunc(method+" "+path, handler)
}

func (a *API) requirePublic(method, suffix string, handler http.HandlerFunc) {
	a.addRoute(method, suffix, routeEntry{public: true}, handler)
}

func (a *API) requireAuthOnly(method, suffix string, handler http.HandlerFunc) {
	a.addRoute(method, suffix, routeEntry{authOnly: true}, handler)
}

func (a *API) requirePerm(method, suffix string, handler http.HandlerFunc, perms ...string) {
	a.addRoute(method, suffix, routeEntry{permissions: perms}, handler)
}

func (a *API) requireAnyPerm(method, suffix string, handler http.HandlerFunc, anyOf ...string) {
	a.addRoute(method, suffix, routeEntry{anyOf: anyOf}, handler)
}

// v03ResponseWriter marks responses flowing through the v0.3 middleware so
// WriteError applies the v0.3 status/error mapping.
type v03ResponseWriter struct{ http.ResponseWriter }

// Routes returns the management handler. The v0.3 default-protection
// middleware is active only when the administrator auth and RBAC use cases are
// wired; legacy v0.2 assembly keeps its original behavior.
func (a *API) Routes() http.Handler {
	if a.deps.AdminAuth == nil || a.deps.RBAC == nil {
		return a.mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.serveV03(&v03ResponseWriter{ResponseWriter: w}, r)
	})
}

func (a *API) matchRoute(method, path string) *routeEntry {
	for i := range a.routeList {
		e := &a.routeList[i]
		if e.method == method && matchPath(e.path, path) {
			return e
		}
	}
	return nil
}

// setPathValues populates r's path-value map for {placeholders} in pattern.
func setPathValues(r *http.Request, pattern, path string) {
	ps := strings.Split(strings.Trim(pattern, "/"), "/")
	xs := strings.Split(strings.Trim(path, "/"), "/")
	if len(ps) != len(xs) {
		return
	}
	for i := range ps {
		if strings.HasPrefix(ps[i], "{") && strings.HasSuffix(ps[i], "}") {
			name := strings.Trim(ps[i], "{}")
			if !strings.Contains(name, " ") {
				r.SetPathValue(name, xs[i])
			}
		}
	}
}

func matchPath(pattern, path string) bool {
	ps := strings.Split(strings.Trim(pattern, "/"), "/")
	xs := strings.Split(strings.Trim(path, "/"), "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if strings.HasPrefix(ps[i], "{") && strings.HasSuffix(ps[i], "}") {
			if xs[i] == "" {
				return false
			}
			continue
		}
		if ps[i] != xs[i] {
			return false
		}
	}
	return true
}

func (a *API) serveV03(w http.ResponseWriter, r *http.Request) {
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	route := a.matchRoute(method, r.URL.Path)
	if route != nil {
		// serveV03 bypasses ServeMux dispatch, so path values must be set
		// manually for r.PathValue in handlers.
		setPathValues(r, route.path, r.URL.Path)
	}
	if route != nil && route.public {
		route.handler(w, r)
		return
	}

	cred := requestCredentials(r)
	allowPassword := r.URL.Path == a.deps.BasePath+"/auth/password" ||
		r.URL.Path == a.deps.BasePath+"/auth/logout"
	cred.AllowPasswordChange = allowPassword

	principal, err := a.deps.AdminAuth.Authenticate(r.Context(), cred)
	if err != nil {
		writeV03Error(w, err)
		return
	}

	if route == nil {
		if isAuditMutation(r.Method, r.URL.Path, a.deps.BasePath) {
			w.Header().Set("Allow", "GET")
			WriteJSON(w, http.StatusMethodNotAllowed, ErrBody{Error: ErrDetail{
				Category: string(domain.CategoryValidation),
				Code:     domain.CodeInvalidArguments,
				Message:  "method not allowed",
			}})
			return
		}
		writeV03Error(w, domain.NewError(domain.CategoryAuthorization, domain.CodeForbidden, "forbidden"))
		return
	}

	ctx := context.WithValue(r.Context(), ctxAdminPrincipal, principal)
	ctx = context.WithValue(ctx, ctxRequestCredentials, cred)
	if route.authOnly {
		route.handler(w, r.WithContext(ctx))
		return
	}

	perms, err := a.deps.RBAC.EffectivePermissions(ctx, principal.Roles)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	rp := rbac.Principal{
		UserID:        principal.User.ID,
		Roles:         principal.Roles,
		Perms:         perms,
		SourceIP:      cred.SourceIP,
		CorrelationID: cred.CorrelationID,
	}
	if len(route.permissions) > 0 {
		for _, perm := range route.permissions {
			if err := a.deps.RBAC.RequirePermission(ctx, rp, perm); err != nil {
				writeV03Error(w, err)
				return
			}
		}
	} else if len(route.anyOf) > 0 {
		allowed := false
		for _, perm := range route.anyOf {
			if err := a.deps.RBAC.RequirePermission(ctx, rp, perm); err == nil {
				allowed = true
				break
			}
		}
		if !allowed {
			writeV03Error(w, domain.NewError(domain.CategoryAuthorization, domain.CodeForbidden, "permission denied"))
			return
		}
	} else if !route.authOnly {
		// Any non-public route must declare permission keys.
		writeV03Error(w, domain.NewError(domain.CategoryAuthorization, domain.CodeForbidden, "permission denied"))
		return
	}
	ctx = context.WithValue(ctx, ctxRBACPrincipal, rp)
	route.handler(w, r.WithContext(ctx))
}

func isAuditMutation(method, path, base string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		return false
	}
	return path == base+"/audit" || strings.HasPrefix(path, base+"/audit/")
}

func requestCredentials(r *http.Request) adminauth.RequestCredentials {
	cred := adminauth.RequestCredentials{
		SourceIP:      sourceIP(r),
		UserAgent:     r.UserAgent(),
		CorrelationID: r.Header.Get("X-Correlation-ID"),
		StateChanging: r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions,
		CSRFHeader:    r.Header.Get("X-CSRF-Token"),
	}
	if c, err := r.Cookie("api2mcp_session"); err == nil {
		cred.SessionToken = c.Value
	}
	if h := strings.TrimSpace(r.Header.Get("Authorization")); h != "" {
		if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
			cred.BearerToken = strings.TrimSpace(h[7:])
		} else {
			cred.BearerToken = h
		}
	}
	return cred
}

func sourceIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func adminPrincipalFrom(r *http.Request) *adminauth.Principal {
	p, _ := r.Context().Value(ctxAdminPrincipal).(*adminauth.Principal)
	return p
}

func rbacPrincipalFrom(r *http.Request) rbac.Principal {
	p, _ := r.Context().Value(ctxRBACPrincipal).(rbac.Principal)
	return p
}

func requestCredentialsFrom(r *http.Request) adminauth.RequestCredentials {
	c, _ := r.Context().Value(ctxRequestCredentials).(adminauth.RequestCredentials)
	return c
}

func (a *API) v03Mode() bool {
	return a.deps.AdminAuth != nil && a.deps.RBAC != nil
}

// requireToolHighRiskRole enforces the High/Critical role override for publish
// and disable (admin-api-v0.3.md §6). Legacy v0.2 assembly is unaffected.
func (a *API) requireToolHighRiskRole(w http.ResponseWriter, r *http.Request, toolID string) bool {
	if !a.v03Mode() || a.deps.Policies == nil {
		return true
	}
	pol, err := a.deps.Policies.GetPolicy(r.Context(), toolID)
	if err != nil {
		if domain.HasCode(err, domain.CodeNotFound) {
			return true
		}
		writeV03Error(w, err)
		return false
	}
	if !pol.RiskLevel.IsHighOrCritical() {
		return true
	}
	if err := requireHighRiskRole(r); err != nil {
		writeV03Error(w, err)
		return false
	}
	return true
}

func (a *API) currentPolicyVersion(r *http.Request, toolID string) any {
	if a.deps.Policies == nil {
		return nil
	}
	pol, err := a.deps.Policies.GetPolicy(r.Context(), toolID)
	if err != nil {
		return nil
	}
	return pol.PolicyVersion
}

func requireHighRiskRole(r *http.Request) error {
	rp := rbacPrincipalFrom(r)
	for _, role := range rp.Roles {
		if role == domain.RoleIDSecurityAdministrator || role == domain.RoleIDAdministrator {
			return nil
		}
	}
	return domain.NewError(domain.CategoryAuthorization, domain.CodeForbidden, "permission denied")
}

// mapV03Error applies the v0.3 management error mapping (contracts-index-v0.3
// §2): INVALID_ARGUMENTS/MALFORMED_REQUEST are 400 and NOT_FOUND carries the
// Authorization category with a fixed message.
func mapV03Error(err error) (int, ErrBody) {
	if ge := gatewayErrorOf(err); ge != nil {
		if ge.Code == domain.CodeNotFound {
			return http.StatusNotFound, ErrBody{Error: ErrDetail{
				Category: string(domain.CategoryAuthorization),
				Code:     domain.CodeNotFound,
				Message:  "resource not found",
			}}
		}
		if ge.Code == domain.CodeInvalidArguments || ge.Code == domain.CodeMalformedRequest {
			return http.StatusBadRequest, ErrBody{Error: ErrDetail{
				Category: string(ge.Category), Code: ge.Code, Message: ge.Message, Details: ge.Details,
			}}
		}
	}
	return MapError(err)
}

func gatewayErrorOf(err error) *domain.GatewayError {
	var throttled *adminauth.ThrottledError
	if errors.As(err, &throttled) && throttled != nil {
		return throttled.GatewayError
	}
	var ge *domain.GatewayError
	if errors.As(err, &ge) {
		return ge
	}
	return nil
}

func writeV03Error(w http.ResponseWriter, err error) {
	var throttled *adminauth.ThrottledError
	if errors.As(err, &throttled) && throttled != nil {
		setRetryAfter(w, throttled.RetryAfter)
	}
	status, body := mapV03Error(err)
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="api2mcp-admin"`)
	}
	if status == http.StatusTooManyRequests {
		if secs, ok := retryAfterFromDetails(body.Error.Details); ok {
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
	}
	WriteJSON(w, status, body)
}

func retryAfterFromDetails(details []domain.FieldDetail) (int, bool) {
	for _, d := range details {
		if d.Field == "retry_after" {
			if v, err := strconv.Atoi(d.Reason); err == nil {
				return v, true
			}
		}
	}
	return 0, false
}

func setRetryAfter(w http.ResponseWriter, d time.Duration) {
	if d < time.Second {
		d = time.Second
	}
	secs := int(math.Ceil(d.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(secs))
}

// ---- authentication endpoints ----

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (a *API) handleV03Login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	cred := requestCredentials(r)
	res, err := a.deps.AdminAuth.Login(r.Context(), adminauth.LoginInput{
		Username: req.Username, Password: req.Password,
		SourceIP: cred.SourceIP, UserAgent: cred.UserAgent, CorrelationID: cred.CorrelationID,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	setCookiePair(w, res.Cookies.SessionCookie, true, res.Cookies.Secure)
	setCookiePair(w, res.Cookies.CSRFCookie, false, res.Cookies.Secure)
	w.Header().Set("Cache-Control", "no-store")
	WriteJSON(w, http.StatusOK, map[string]any{
		"admin_user": map[string]any{
			"id":                   res.AdminUserID,
			"username":             res.Username,
			"must_change_password": res.MustChangePassword,
		},
		"csrf_token": res.CSRFToken,
		"admin_jwt":  res.AdminJWT,
		"token_type": res.TokenType,
		"expires_in": res.ExpiresIn,
	})
}

func setCookiePair(w http.ResponseWriter, pair string, httpOnly, secure bool) {
	name, value, ok := strings.Cut(pair, "=")
	if !ok {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", HttpOnly: httpOnly,
		SameSite: http.SameSiteLaxMode, Secure: secure,
	})
}

func clearCookie(w http.ResponseWriter, name string, httpOnly, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: httpOnly,
		SameSite: http.SameSiteLaxMode, Secure: secure,
	})
}

func (a *API) handleV03Logout(w http.ResponseWriter, r *http.Request) {
	cred := requestCredentialsFrom(r)
	if err := a.deps.AdminAuth.Logout(r.Context(), cred); err != nil {
		writeV03Error(w, err)
		return
	}
	clearCookie(w, "api2mcp_session", true, false)
	clearCookie(w, "api2mcp_csrf", false, false)
	w.WriteHeader(http.StatusNoContent)
}

type changePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

func (a *API) handleV03ChangePassword(w http.ResponseWriter, r *http.Request) {
	var req changePasswordRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	p := adminPrincipalFrom(r)
	if _, err := a.deps.AdminAuth.ChangePassword(r.Context(), p, adminauth.ChangePasswordInput{
		OldPassword: req.OldPassword, NewPassword: req.NewPassword,
	}); err != nil {
		writeV03Error(w, err)
		return
	}
	// V3A-07: no new session, no admin_jwt, no Set-Cookie, no csrf_token.
	w.Header().Set("Cache-Control", "no-store")
	WriteJSON(w, http.StatusOK, map[string]any{
		"password_changed":     true,
		"must_change_password": false,
	})
}
