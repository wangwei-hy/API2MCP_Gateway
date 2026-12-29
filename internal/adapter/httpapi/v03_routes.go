// v0.3 管理面端点：用户、角色、Client、API Key、JWT 映射、Credential、
// 策略与审计（admin-api-v0.3.md §2～§8，T-V03-15）。

package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/audit"
	"github.com/api2mcp/gateway/internal/application/clientauth"
	"github.com/api2mcp/gateway/internal/application/credential"
	"github.com/api2mcp/gateway/internal/application/policy"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/application/rbac"
	"github.com/api2mcp/gateway/internal/application/service"
	"github.com/api2mcp/gateway/internal/domain"
)

func (a *API) routesV03() {
	a.requirePublic("POST", "/auth/login", a.handleV03Login)
	a.requireAuthOnly("POST", "/auth/logout", a.handleV03Logout)
	a.requireAuthOnly("POST", "/auth/password", a.handleV03ChangePassword)

	a.requirePerm("GET", "/users", a.handleV03ListUsers, domain.PermUserRead)
	a.requirePerm("GET", "/users/{id}", a.handleV03GetUser, domain.PermUserRead)
	a.requirePerm("POST", "/users", a.handleV03CreateUser, domain.PermUserWrite)
	a.requirePerm("POST", "/users/{id}/disable", a.handleV03DisableUser, domain.PermUserWrite)
	a.requirePerm("POST", "/users/{id}/enable", a.handleV03EnableUser, domain.PermUserWrite)
	a.requirePerm("POST", "/users/{id}/reset-password", a.handleV03ResetPassword, domain.PermUserWrite)
	a.requirePerm("PUT", "/users/{id}/roles", a.handleV03AssignRoles, domain.PermUserWrite)

	a.requirePerm("GET", "/roles", a.handleV03ListRoles, domain.PermRoleRead)
	a.requirePerm("POST", "/roles", a.handleV03CreateRole, domain.PermRoleWrite)
	a.requirePerm("PATCH", "/roles/{id}", a.handleV03UpdateRole, domain.PermRoleWrite)
	a.requirePerm("DELETE", "/roles/{id}", a.handleV03DeleteRole, domain.PermRoleWrite)
	a.requirePerm("GET", "/permissions", a.handleV03Permissions, domain.PermRoleRead)

	a.requirePerm("GET", "/clients", a.handleV03ListClients, domain.PermAPIKeyRead)
	a.requirePerm("POST", "/clients", a.handleV03CreateClient, domain.PermAPIKeyWrite)
	a.requirePerm("PATCH", "/clients/{id}", a.handleV03UpdateClient, domain.PermAPIKeyWrite)
	a.requirePerm("DELETE", "/clients/{id}", a.handleV03DeleteClient, domain.PermAPIKeyWrite)
	a.requirePerm("PUT", "/clients/{id}/roles", a.handleV03SetClientRoles, domain.PermAPIKeyWrite)

	a.requirePerm("GET", "/apikeys", a.handleV03ListAPIKeys, domain.PermAPIKeyRead)
	a.requirePerm("POST", "/apikeys", a.handleV03CreateAPIKey, domain.PermAPIKeyWrite)
	a.requirePerm("POST", "/apikeys/{id}/disable", a.handleV03DisableAPIKey, domain.PermAPIKeyWrite)
	a.requirePerm("POST", "/apikeys/{id}/enable", a.handleV03EnableAPIKey, domain.PermAPIKeyWrite)
	a.requirePerm("POST", "/apikeys/{id}/rotate", a.handleV03RotateAPIKey, domain.PermAPIKeyWrite)

	a.requirePerm("GET", "/jwt-mappings", a.handleV03ListJWTMappings, domain.PermAPIKeyRead)
	a.requirePerm("POST", "/jwt-mappings", a.handleV03CreateJWTMapping, domain.PermAPIKeyWrite)
	a.requirePerm("PATCH", "/jwt-mappings/{id}", a.handleV03UpdateJWTMapping, domain.PermAPIKeyWrite)
	a.requirePerm("DELETE", "/jwt-mappings/{id}", a.handleV03DeleteJWTMapping, domain.PermAPIKeyWrite)

	a.requirePerm("GET", "/credentials", a.handleV03ListCredentials, domain.PermCredentialRead)
	a.requirePerm("GET", "/credentials/{id}", a.handleV03GetCredential, domain.PermCredentialRead)
	a.requirePerm("POST", "/credentials", a.handleV03CreateCredential, domain.PermCredentialWrite)
	a.requirePerm("PUT", "/credentials/{id}/value", a.handleV03RotateCredential, domain.PermCredentialWrite)
	a.requirePerm("POST", "/credentials/{id}/disable", a.handleV03DisableCredential, domain.PermCredentialWrite)
	a.requirePerm("POST", "/credentials/{id}/enable", a.handleV03EnableCredential, domain.PermCredentialWrite)
	a.requirePerm("DELETE", "/credentials/{id}", a.handleV03DeleteCredential, domain.PermCredentialWrite)
	a.requirePerm("PUT", "/services/{id}/credential", a.handleV03BindServiceCredential, domain.PermCredentialWrite, domain.PermServiceWrite)

	a.requireAnyPerm("GET", "/tools/{id}/policy", a.handleV03GetPolicy, domain.PermToolRead, domain.PermPolicyRead)
	a.requirePerm("PUT", "/tools/{id}/policy", a.handleV03UpsertPolicy, domain.PermPolicyWrite)

	a.requirePerm("GET", "/audit", a.handleV03ListAudit, domain.PermAuditRead)
	a.requirePerm("GET", "/audit/{audit_id}", a.handleV03GetAudit, domain.PermAuditRead)
}

// ---- shared helpers ----

func (a *API) needV03(w http.ResponseWriter, ok bool) bool {
	if !ok {
		writeV03Error(w, domain.NewError(domain.CategoryInternal, domain.CodeDatabaseUnavailable, "use case is not configured"))
		return false
	}
	return true
}

func pageParams(r *http.Request) (ports.Page, int, int) {
	page, size, offset := ParsePage(r)
	return ports.Page{Offset: offset, Limit: size}, page, size
}

func writePage(w http.ResponseWriter, status int, items any, total, page, size int) {
	WriteJSON(w, status, map[string]any{"items": items, "total": total, "page": page, "size": size})
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func adminUserID(r *http.Request) string {
	if p := adminPrincipalFrom(r); p != nil {
		return p.User.ID
	}
	return ""
}

// ---- users ----

func userDTO(v rbac.UserView) map[string]any {
	return map[string]any{
		"id":                   v.ID,
		"username":             v.Username,
		"status":               string(v.Status),
		"must_change_password": v.MustChangePassword,
		"roles":                nonNilStrings(v.Roles),
	}
}

func (a *API) handleV03ListUsers(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	users, err := a.deps.RBAC.ListUsers(r.Context(), rbacPrincipalFrom(r))
	if err != nil {
		writeV03Error(w, err)
		return
	}
	items := make([]map[string]any, 0, len(users))
	for _, u := range users {
		items = append(items, userDTO(u))
	}
	page, size, _ := ParsePage(r)
	writePage(w, http.StatusOK, items, len(items), page, size)
}

func (a *API) handleV03GetUser(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	users, err := a.deps.RBAC.ListUsers(r.Context(), rbacPrincipalFrom(r))
	if err != nil {
		writeV03Error(w, err)
		return
	}
	id := r.PathValue("id")
	for _, u := range users {
		if u.ID == id {
			WriteJSON(w, http.StatusOK, userDTO(u))
			return
		}
	}
	writeV03Error(w, notFoundError())
}

type createUserRequest struct {
	Username string   `json:"username"`
	Password string   `json:"password"`
	RoleIDs  []string `json:"role_ids"`
}

func (a *API) handleV03CreateUser(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	var req createUserRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	u, err := a.deps.RBAC.CreateUser(r.Context(), rbacPrincipalFrom(r), rbac.CreateUserInput{
		Username: req.Username, Password: req.Password, RoleIDs: req.RoleIDs,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, userDTO(*u))
}

func (a *API) handleV03SetUserStatus(w http.ResponseWriter, r *http.Request, enable bool) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	u, err := a.deps.RBAC.SetUserStatus(r.Context(), rbacPrincipalFrom(r), rbac.UserStatusInput{
		UserID: r.PathValue("id"), Enable: enable,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, userDTO(*u))
}

func (a *API) handleV03DisableUser(w http.ResponseWriter, r *http.Request) {
	a.handleV03SetUserStatus(w, r, false)
}

func (a *API) handleV03EnableUser(w http.ResponseWriter, r *http.Request) {
	a.handleV03SetUserStatus(w, r, true)
}

type resetPasswordRequest struct {
	NewPassword string `json:"new_password"`
}

func (a *API) handleV03ResetPassword(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	var req resetPasswordRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	if err := a.deps.RBAC.ResetPassword(r.Context(), rbacPrincipalFrom(r), rbac.ResetPasswordInput{
		UserID: r.PathValue("id"), NewPassword: req.NewPassword,
	}); err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"password_reset": true, "must_change_password": true})
}

type rolesRequest struct {
	RoleIDs []string `json:"role_ids"`
}

func (a *API) handleV03AssignRoles(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	var req rolesRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	u, err := a.deps.RBAC.AssignRoles(r.Context(), rbacPrincipalFrom(r), rbac.AssignRolesInput{
		UserID: r.PathValue("id"), RoleIDs: req.RoleIDs,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, userDTO(*u))
}

// ---- roles & permissions ----

func roleDTO(v rbac.RoleView) map[string]any {
	return map[string]any{
		"id":          v.ID,
		"name":        v.Name,
		"builtin":     v.Builtin,
		"permissions": nonNilStrings(v.Permissions),
	}
}

func (a *API) handleV03ListRoles(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	roles, err := a.deps.RBAC.ListRoles(r.Context(), rbacPrincipalFrom(r))
	if err != nil {
		writeV03Error(w, err)
		return
	}
	items := make([]map[string]any, 0, len(roles))
	for _, role := range roles {
		items = append(items, roleDTO(role))
	}
	page, size, _ := ParsePage(r)
	writePage(w, http.StatusOK, items, len(items), page, size)
}

type roleWriteRequest struct {
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
}

func (a *API) handleV03CreateRole(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	var req roleWriteRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	role, err := a.deps.RBAC.CreateRole(r.Context(), rbacPrincipalFrom(r), rbac.CreateRoleInput{
		Name: req.Name, Permissions: req.Permissions,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, roleDTO(*role))
}

func (a *API) handleV03UpdateRole(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	var req roleWriteRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	role, err := a.deps.RBAC.UpdateRole(r.Context(), rbacPrincipalFrom(r), rbac.UpdateRoleInput{
		RoleID: r.PathValue("id"), Permissions: req.Permissions,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, roleDTO(*role))
}

func (a *API) handleV03DeleteRole(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	if err := a.deps.RBAC.DeleteRole(r.Context(), rbacPrincipalFrom(r), r.PathValue("id")); err != nil {
		writeV03Error(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleV03Permissions(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	cat, err := a.deps.RBAC.Permissions(r.Context(), rbacPrincipalFrom(r))
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{
		"keys":          nonNilStrings(cat.Keys),
		"builtin_roles": cat.BuiltinMatrix,
	})
}

// ---- clients ----

func clientDTO(c clientauth.ManagedClient) map[string]any {
	return map[string]any{
		"client_id":  c.ID,
		"name":       c.Name,
		"status":     c.Status,
		"roles":      nonNilStrings(c.Roles),
		"created_at": c.CreatedAt,
		"updated_at": c.UpdatedAt,
	}
}

func (a *API) handleV03ListClients(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	p, page, size := pageParams(r)
	clients, total, err := a.deps.ClientAuth.ListClients(r.Context(), p)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	items := make([]map[string]any, 0, len(clients))
	for _, c := range clients {
		items = append(items, clientDTO(c))
	}
	writePage(w, http.StatusOK, items, total, page, size)
}

type createClientRequest struct {
	Name string `json:"name"`
}

func (a *API) handleV03CreateClient(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	var req createClientRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	cred := requestCredentialsFrom(r)
	c, err := a.deps.ClientAuth.CreateClient(r.Context(), req.Name, adminUserID(r), cred.SourceIP, cred.CorrelationID)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, clientDTO(*c))
}

type updateClientRequest struct {
	Name   *string `json:"name"`
	Status *string `json:"status"`
}

func (a *API) handleV03UpdateClient(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	var req updateClientRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	cred := requestCredentialsFrom(r)
	c, err := a.deps.ClientAuth.UpdateClient(r.Context(), clientauth.UpdateClientInput{
		ID: r.PathValue("id"), Name: req.Name, Status: req.Status,
		ActorID: adminUserID(r), SourceIP: cred.SourceIP, CorrelationID: cred.CorrelationID,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, clientDTO(*c))
}

func (a *API) handleV03DeleteClient(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	cred := requestCredentialsFrom(r)
	if err := a.deps.ClientAuth.DeleteClient(r.Context(), r.PathValue("id"), adminUserID(r), cred.SourceIP, cred.CorrelationID); err != nil {
		writeV03Error(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) handleV03SetClientRoles(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.RBAC != nil) {
		return
	}
	var req rolesRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	roles, err := a.deps.RBAC.SetClientRoles(r.Context(), rbacPrincipalFrom(r), rbac.ClientRolesInput{
		ClientID: r.PathValue("id"), RoleIDs: req.RoleIDs,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"client_id": r.PathValue("id"), "roles": nonNilStrings(roles)})
}

// ---- API keys ----

func apiKeyDTO(m clientauth.APIKeyMetadata) map[string]any {
	return map[string]any{
		"id":         m.ID,
		"client_id":  m.ClientID,
		"name":       m.Name,
		"prefix":     m.Prefix,
		"last4":      m.Last4,
		"status":     string(m.Status),
		"expires_at": m.ExpiresAt,
		"rotation":   m.Rotation,
	}
}

func apiKeySecretDTO(s clientauth.APIKeySecret) map[string]any {
	return map[string]any{
		"id":         s.ID,
		"client_id":  s.ClientID,
		"name":       s.Name,
		"api_key":    s.APIKey,
		"prefix":     s.Prefix,
		"last4":      s.Last4,
		"rotation":   s.Rotation,
		"expires_at": s.ExpiresAt,
	}
}

func (a *API) handleV03ListAPIKeys(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	p, page, size := pageParams(r)
	keys, total, err := a.deps.ClientAuth.ListAPIKeys(r.Context(), strings.TrimSpace(r.URL.Query().Get("client_id")), p)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	items := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		items = append(items, apiKeyDTO(k))
	}
	writePage(w, http.StatusOK, items, total, page, size)
}

type createAPIKeyRequest struct {
	ClientID  string     `json:"client_id"`
	Name      string     `json:"name"`
	ExpiresAt *time.Time `json:"expires_at"`
}

func (a *API) handleV03CreateAPIKey(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	var req createAPIKeyRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	cred := requestCredentialsFrom(r)
	if _, err := a.deps.ClientAuth.GetClient(r.Context(), req.ClientID); err != nil {
		writeV03Error(w, err)
		return
	}
	secret, err := a.deps.ClientAuth.CreateAPIKey(r.Context(), clientauth.CreateAPIKeyInput{
		ClientID: req.ClientID, Name: req.Name, ExpiresAt: req.ExpiresAt,
		SourceIP: cred.SourceIP, CorrelationID: cred.CorrelationID,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, apiKeySecretDTO(*secret))
}

func (a *API) handleV03SetAPIKeyStatus(w http.ResponseWriter, r *http.Request, enable bool) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	cred := requestCredentialsFrom(r)
	id := r.PathValue("id")
	if err := a.deps.ClientAuth.SetAPIKeyStatus(r.Context(), id, enable, cred.SourceIP, cred.CorrelationID); err != nil {
		writeV03Error(w, err)
		return
	}
	status := "disabled"
	if enable {
		status = "active"
	}
	WriteJSON(w, http.StatusOK, map[string]any{"id": id, "status": status})
}

func (a *API) handleV03DisableAPIKey(w http.ResponseWriter, r *http.Request) {
	a.handleV03SetAPIKeyStatus(w, r, false)
}

func (a *API) handleV03EnableAPIKey(w http.ResponseWriter, r *http.Request) {
	a.handleV03SetAPIKeyStatus(w, r, true)
}

func (a *API) handleV03RotateAPIKey(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	cred := requestCredentialsFrom(r)
	secret, err := a.deps.ClientAuth.RotateAPIKey(r.Context(), r.PathValue("id"), cred.SourceIP, cred.CorrelationID)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, apiKeySecretDTO(*secret))
}

// ---- JWT mappings ----

func jwtMappingDTO(m domain.ClientJwtIdentityMapping) map[string]any {
	return map[string]any{
		"id":          m.ID,
		"issuer":      m.Issuer,
		"subject":     m.Subject,
		"client_id":   m.ClientID,
		"config_name": m.ConfigName,
	}
}

func (a *API) handleV03ListJWTMappings(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	p, page, size := pageParams(r)
	rows, total, err := a.deps.ClientAuth.ListJWTMappings(r.Context(), p)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, m := range rows {
		items = append(items, jwtMappingDTO(m))
	}
	writePage(w, http.StatusOK, items, total, page, size)
}

type createJWTMappingRequest struct {
	Issuer     string  `json:"issuer"`
	Subject    string  `json:"subject"`
	ClientID   string  `json:"client_id"`
	ConfigName *string `json:"config_name"`
}

func (a *API) handleV03CreateJWTMapping(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	var req createJWTMappingRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	cred := requestCredentialsFrom(r)
	m, err := a.deps.ClientAuth.CreateJWTMapping(r.Context(), clientauth.CreateJWTMappingInput{
		Issuer: req.Issuer, Subject: req.Subject, ClientID: req.ClientID, ConfigName: req.ConfigName,
		ActorID: adminUserID(r), SourceIP: cred.SourceIP, CorrelationID: cred.CorrelationID,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, jwtMappingDTO(*m))
}

type updateJWTMappingRequest struct {
	ClientID   *string `json:"client_id"`
	ConfigName *string `json:"config_name"`
}

func (a *API) handleV03UpdateJWTMapping(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	var req updateJWTMappingRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	cred := requestCredentialsFrom(r)
	m, err := a.deps.ClientAuth.UpdateJWTMapping(r.Context(), clientauth.UpdateJWTMappingInput{
		ID: r.PathValue("id"), ClientID: req.ClientID, ConfigName: req.ConfigName,
		ActorID: adminUserID(r), SourceIP: cred.SourceIP, CorrelationID: cred.CorrelationID,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, jwtMappingDTO(*m))
}

func (a *API) handleV03DeleteJWTMapping(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ClientAuth != nil) {
		return
	}
	cred := requestCredentialsFrom(r)
	if err := a.deps.ClientAuth.DeleteJWTMapping(r.Context(), r.PathValue("id"), adminUserID(r), cred.SourceIP, cred.CorrelationID); err != nil {
		writeV03Error(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- credentials ----

func credentialDTO(m credential.Metadata) map[string]any {
	var lastUsed any
	if !m.LastUsedAt.IsZero() {
		lastUsed = m.LastUsedAt
	}
	return map[string]any{
		"id":             m.ID,
		"name":           m.Name,
		"type":           string(m.Type),
		"header_name":    m.HeaderName,
		"status":         string(m.Status),
		"active_version": m.ActiveVersion,
		"created_at":     m.CreatedAt,
		"updated_at":     m.UpdatedAt,
		"last_used_at":   lastUsed,
	}
}

func (a *API) handleV03ListCredentials(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Credentials != nil) {
		return
	}
	p, page, size := pageParams(r)
	rows, total, err := a.deps.Credentials.List(r.Context(), p)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, m := range rows {
		items = append(items, credentialDTO(m))
	}
	writePage(w, http.StatusOK, items, total, page, size)
}

func (a *API) handleV03GetCredential(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Credentials != nil) {
		return
	}
	m, err := a.deps.Credentials.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, credentialDTO(*m))
}

type createCredentialRequest struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	HeaderName string `json:"header_name"`
	Value      string `json:"value"`
}

func (a *API) handleV03CreateCredential(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Credentials != nil) {
		return
	}
	var req createCredentialRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	cred := requestCredentialsFrom(r)
	m, err := a.deps.Credentials.Create(r.Context(), credential.CreateInput{
		Name: req.Name, Type: domain.CredentialType(req.Type), HeaderName: req.HeaderName, Secret: req.Value,
		SourceIP: cred.SourceIP, CorrelationID: cred.CorrelationID,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusCreated, credentialDTO(*m))
}

type credentialValueRequest struct {
	Value string `json:"value"`
}

func (a *API) handleV03RotateCredential(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Credentials != nil) {
		return
	}
	var req credentialValueRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	cred := requestCredentialsFrom(r)
	m, err := a.deps.Credentials.Rotate(r.Context(), r.PathValue("id"), req.Value, cred.SourceIP, cred.CorrelationID)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, credentialDTO(*m))
}

func (a *API) handleV03SetCredentialStatus(w http.ResponseWriter, r *http.Request, enable bool) {
	if !a.needV03(w, a.deps.Credentials != nil) {
		return
	}
	cred := requestCredentialsFrom(r)
	m, err := a.deps.Credentials.SetStatus(r.Context(), r.PathValue("id"), enable, cred.SourceIP, cred.CorrelationID)
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, credentialDTO(*m))
}

func (a *API) handleV03DisableCredential(w http.ResponseWriter, r *http.Request) {
	a.handleV03SetCredentialStatus(w, r, false)
}

func (a *API) handleV03EnableCredential(w http.ResponseWriter, r *http.Request) {
	a.handleV03SetCredentialStatus(w, r, true)
}

func (a *API) handleV03DeleteCredential(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Credentials != nil) {
		return
	}
	cred := requestCredentialsFrom(r)
	if err := a.deps.Credentials.Delete(r.Context(), r.PathValue("id"), cred.SourceIP, cred.CorrelationID); err != nil {
		writeV03Error(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type bindCredentialRequest struct {
	CredentialID *string `json:"credential_id"`
}

func (a *API) handleV03BindServiceCredential(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.ServiceCredentials != nil) {
		return
	}
	var req bindCredentialRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	serviceID := r.PathValue("id")
	if req.CredentialID == nil {
		svc, err := a.deps.ServiceCredentials.UnbindCredential(r.Context(), serviceID)
		if err != nil {
			writeV03Error(w, err)
			return
		}
		WriteJSON(w, http.StatusOK, map[string]any{"service_id": svc.ID, "credential_id": nil})
		return
	}
	svc, err := a.deps.ServiceCredentials.BindCredential(r.Context(), service.BindCredentialInput{
		ServiceID: serviceID, CredentialID: *req.CredentialID,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"service_id": svc.ID, "credential_id": svc.ActiveCredentialID})
}

// ---- tool policy ----

func policyDTO(p domain.ToolPolicy) map[string]any {
	return map[string]any{
		"tool_id":                 p.ToolID,
		"risk_level":              string(p.RiskLevel),
		"allow_roles":             nonNilStrings(p.AllowRoles),
		"allow_client_ids":        nonNilStrings(p.AllowClientIDs),
		"deny_client_ids":         nonNilStrings(p.DenyClientIDs),
		"allow_all_authenticated": p.AllowAllAuthenticated,
		"rate_limit_per_minute":   p.RateLimitPerMinute,
		"confirmation_required":   p.ConfirmationRequired,
		"policy_version":          p.PolicyVersion,
		"source":                  string(p.Source),
		"updated_at":              p.UpdatedAt,
	}
}

func (a *API) handleV03GetPolicy(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Policies != nil) {
		return
	}
	pol, err := a.deps.Policies.GetPolicy(r.Context(), r.PathValue("id"))
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, policyDTO(*pol))
}

type policyWriteRequest struct {
	RiskLevel             string   `json:"risk_level"`
	AllowRoles            []string `json:"allow_roles"`
	AllowClientIDs        []string `json:"allow_client_ids"`
	DenyClientIDs         []string `json:"deny_client_ids"`
	AllowAllAuthenticated bool     `json:"allow_all_authenticated"`
	RateLimitPerMinute    int      `json:"rate_limit_per_minute"`
	ConfirmationRequired  bool     `json:"confirmation_required"`
}

func (a *API) handleV03UpsertPolicy(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Policies != nil) {
		return
	}
	var req policyWriteRequest
	if err := DecodeJSON(r, a.deps.MaxBodyBytes, &req); err != nil {
		writeV03Error(w, err)
		return
	}
	if domain.RiskLevel(req.RiskLevel).IsHighOrCritical() {
		if err := requireHighRiskRole(r); err != nil {
			writeV03Error(w, err)
			return
		}
	}
	pol, err := a.deps.Policies.UpsertPolicy(r.Context(), adminUserID(r), r.PathValue("id"), policy.PolicyInput{
		RiskLevel: req.RiskLevel, AllowRoles: req.AllowRoles, AllowClientIDs: req.AllowClientIDs,
		DenyClientIDs: req.DenyClientIDs, AllowAllAuthenticated: req.AllowAllAuthenticated,
		RateLimitPerMinute: req.RateLimitPerMinute, ConfirmationRequired: req.ConfirmationRequired,
	})
	if err != nil {
		writeV03Error(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, policyDTO(*pol))
}

// ---- audit (read only) ----

var auditQueryKeys = map[string]bool{
	"from": true, "to": true, "actor_type": true, "actor_id": true, "action": true,
	"resource_type": true, "resource_id": true, "outcome": true, "test": true,
	"page": true, "size": true,
}

func auditEventDTO(e domain.AuditEvent) map[string]any {
	var details any = e.Details
	if e.Details == nil {
		details = map[string]any{}
	}
	return map[string]any{
		"audit_id":              e.AuditID,
		"occurred_at":           e.OccurredAt,
		"actor_type":            string(e.ActorType),
		"actor_id":              e.ActorID,
		"action":                e.Action,
		"resource_type":         e.ResourceType,
		"resource_id":           e.ResourceID,
		"outcome":               string(e.Outcome),
		"reason_code":           e.ReasonCode,
		"policy_version":        e.PolicyVersion,
		"confirmation_required": e.ConfirmationRequired,
		"test":                  e.Test,
		"user_identity":         nil,
		"source_ip":             e.SourceIP,
		"user_agent":            e.UserAgent,
		"correlation_id":        e.CorrelationID,
		"details":               details,
	}
}

func (a *API) handleV03ListAudit(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Audit != nil) {
		return
	}
	q := r.URL.Query()
	for key := range q {
		if !auditQueryKeys[key] {
			writeV03Error(w, fieldError("unknown audit filter: "+key))
			return
		}
	}
	page, size, offset := ParsePage(r)
	query := ports.AuditQuery{
		ActorID:      strings.TrimSpace(q.Get("actor_id")),
		Action:       strings.TrimSpace(q.Get("action")),
		ResourceType: strings.TrimSpace(q.Get("resource_type")),
		ResourceID:   strings.TrimSpace(q.Get("resource_id")),
	}
	if raw := strings.TrimSpace(q.Get("from")); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeV03Error(w, fieldError("from must be RFC3339"))
			return
		}
		query.From = &t
	}
	if raw := strings.TrimSpace(q.Get("to")); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeV03Error(w, fieldError("to must be RFC3339"))
			return
		}
		query.To = &t
	}
	if query.From != nil && query.To != nil {
		if query.To.Before(*query.From) || query.To.Sub(*query.From) > audit.MaxQuerySpan {
			writeV03Error(w, fieldError("time range must be ordered and at most 90 days"))
			return
		}
	}
	if raw := strings.TrimSpace(q.Get("actor_type")); raw != "" {
		at := domain.AuditActorType(raw)
		if !at.Valid() {
			writeV03Error(w, fieldError("actor_type is invalid"))
			return
		}
		query.ActorType = at
	}
	if raw := strings.TrimSpace(q.Get("outcome")); raw != "" {
		oc := domain.AuditOutcome(raw)
		if !oc.Valid() {
			writeV03Error(w, fieldError("outcome is invalid"))
			return
		}
		query.Outcome = oc
	}
	if raw := strings.TrimSpace(q.Get("test")); raw != "" {
		switch raw {
		case "true":
			v := true
			query.Test = &v
		case "false":
			v := false
			query.Test = &v
		default:
			writeV03Error(w, fieldError("test must be true or false"))
			return
		}
	}
	cred := requestCredentialsFrom(r)
	events, total, err := a.deps.Audit.List(r.Context(), audit.SessionQuery{
		Query: query, Page: ports.Page{Offset: offset, Limit: size},
	}, domain.AuditActorAdminUser, adminUserID(r), cred.CorrelationID)
	if err != nil {
		writeV03Error(w, auditReadError(err))
		return
	}
	items := make([]map[string]any, 0, len(events))
	for _, e := range events {
		items = append(items, auditEventDTO(e))
	}
	writePage(w, http.StatusOK, items, total, page, size)
}

func (a *API) handleV03GetAudit(w http.ResponseWriter, r *http.Request) {
	if !a.needV03(w, a.deps.Audit != nil) {
		return
	}
	auditID := strings.TrimSpace(r.PathValue("audit_id"))
	if auditID == "" {
		writeV03Error(w, notFoundError())
		return
	}
	cred := requestCredentialsFrom(r)
	events, _, err := a.deps.Audit.List(r.Context(), audit.SessionQuery{
		Query: ports.AuditQuery{AuditID: auditID}, Page: ports.Page{Limit: 1},
	}, domain.AuditActorAdminUser, adminUserID(r), cred.CorrelationID)
	if err != nil {
		writeV03Error(w, auditReadError(err))
		return
	}
	if len(events) == 0 {
		writeV03Error(w, notFoundError())
		return
	}
	WriteJSON(w, http.StatusOK, auditEventDTO(events[0]))
}

func auditReadError(err error) error {
	if err == audit.ErrInvalidEvent {
		return fieldError("invalid audit query")
	}
	return err
}

func notFoundError() *domain.GatewayError {
	return domain.NewError(domain.CategoryAuthorization, domain.CodeNotFound, "resource not found")
}
