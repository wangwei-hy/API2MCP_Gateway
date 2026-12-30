// AuditEvent 的 domain ↔ Ent 映射（T-V03-06 唯一 owner，PR-V03-17）。
//
// 本文件的映射函数覆盖 v0.3 全部新增 schema：AdminUser、AdminSession、Role、
// Permission、RoleBinding、ClientIdentity、ClientRoleBinding、ClientApiKey、
// ClientJwtIdentityMapping、ToolPolicy、Credential、CredentialVersion、
// AuditEvent（以及 ApiService.ActiveCredentialID）。T-V03-12 等后续任务只读
// 本文件，不得并发写回。

package ent

import (
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/internal/domain"
)

// adminUserFromEnt maps one AdminUser row to the domain value.
func adminUserFromEnt(e *generated.AdminUser) domain.AdminUser {
	if e == nil {
		return domain.AdminUser{}
	}
	out := domain.AdminUser{
		ID:                 e.ID,
		Username:           e.Username,
		PasswordHash:       e.PasswordHash,
		Status:             domain.AdminUserStatus(e.Status),
		MustChangePassword: e.MustChangePassword,
		AuthVersion:        e.AuthVersion,
		FailedLoginCount:   e.FailedLoginCount,
		CreatedAt:          e.CreatedAt.UTC(),
		UpdatedAt:          e.UpdatedAt.UTC(),
	}
	if e.LockedUntil != nil {
		out.LockedUntil = e.LockedUntil.UTC()
	}
	return out
}

// adminUserToEnt maps a domain AdminUser to an insertable/updatable row.
func adminUserToEnt(u domain.AdminUser) *generated.AdminUser {
	out := &generated.AdminUser{
		ID:                 u.ID,
		Username:           u.Username,
		PasswordHash:       u.PasswordHash,
		Status:             string(u.Status),
		MustChangePassword: u.MustChangePassword,
		AuthVersion:        u.AuthVersion,
		FailedLoginCount:   u.FailedLoginCount,
		CreatedAt:          u.CreatedAt.UTC(),
		UpdatedAt:          u.UpdatedAt.UTC(),
	}
	if !u.LockedUntil.IsZero() {
		t := u.LockedUntil.UTC()
		out.LockedUntil = &t
	}
	return out
}

// adminSessionFromEnt maps one AdminSession row to the domain value.
func adminSessionFromEnt(e *generated.AdminSession) domain.AdminSession {
	if e == nil {
		return domain.AdminSession{}
	}
	return domain.AdminSession{
		ID:                e.ID,
		AdminUserID:       e.AdminUserID,
		TokenHash:         e.TokenHash,
		CSRFTokenHash:     e.CsrfTokenHash,
		AbsoluteExpiresAt: e.AbsoluteExpiresAt.UTC(),
		LastSeenAt:        e.LastSeenAt.UTC(),
		IdleExpiresAt:     e.IdleExpiresAt.UTC(),
		Revoked:           e.Revoked,
	}
}

// adminSessionToEnt maps a domain AdminSession to an insertable row.
func adminSessionToEnt(s domain.AdminSession) *generated.AdminSession {
	return &generated.AdminSession{
		ID:                s.ID,
		AdminUserID:       s.AdminUserID,
		TokenHash:         s.TokenHash,
		CsrfTokenHash:     s.CSRFTokenHash,
		AbsoluteExpiresAt: s.AbsoluteExpiresAt.UTC(),
		LastSeenAt:        s.LastSeenAt.UTC(),
		IdleExpiresAt:     s.IdleExpiresAt.UTC(),
		Revoked:           s.Revoked,
	}
}

// roleFromEnt maps one Role row plus its permission keys to the domain value.
func roleFromEnt(e *generated.Role, permissions []string) domain.Role {
	if e == nil {
		return domain.Role{}
	}
	return domain.Role{
		ID:          e.ID,
		Name:        e.Name,
		Builtin:     e.Builtin,
		Permissions: cloneStrings(permissions),
	}
}

// roleToEnt maps a domain Role to an insertable row. Permissions live in the
// separate permission dictionary and are not a column of roles.
func roleToEnt(r domain.Role) *generated.Role {
	return &generated.Role{
		ID:      r.ID,
		Name:    r.Name,
		Builtin: r.Builtin,
	}
}

// roleBindingFromEnt maps one RoleBinding row to the domain value.
func roleBindingFromEnt(e *generated.RoleBinding) domain.RoleBinding {
	if e == nil {
		return domain.RoleBinding{}
	}
	return domain.RoleBinding{ID: e.ID, UserID: e.UserID, RoleID: e.RoleID}
}

// roleBindingToEnt maps a domain RoleBinding to an insertable row.
func roleBindingToEnt(b domain.RoleBinding) *generated.RoleBinding {
	return &generated.RoleBinding{ID: b.ID, UserID: b.UserID, RoleID: b.RoleID}
}

// clientFromEnt maps one ClientIdentity row to the domain value.
func clientFromEnt(e *generated.ClientIdentity) domain.Client {
	if e == nil {
		return domain.Client{}
	}
	return domain.Client{
		ID:        e.ID,
		Name:      e.Name,
		Status:    e.Status,
		CreatedAt: e.CreatedAt.UTC(),
		UpdatedAt: e.UpdatedAt.UTC(),
	}
}

// clientToEnt maps a domain Client to an insertable/updatable row.
func clientToEnt(c domain.Client) *generated.ClientIdentity {
	return &generated.ClientIdentity{
		ID:        c.ID,
		Name:      c.Name,
		Status:    c.Status,
		CreatedAt: c.CreatedAt.UTC(),
		UpdatedAt: c.UpdatedAt.UTC(),
	}
}

// clientRoleBindingFromEnt maps one ClientRoleBinding row.
func clientRoleBindingFromEnt(e *generated.ClientRoleBinding) domain.ClientRoleBinding {
	if e == nil {
		return domain.ClientRoleBinding{}
	}
	return domain.ClientRoleBinding{ID: e.ID, ClientID: e.ClientID, RoleID: e.RoleID}
}

// clientRoleBindingToEnt maps a domain ClientRoleBinding to an insertable row.
func clientRoleBindingToEnt(b domain.ClientRoleBinding) *generated.ClientRoleBinding {
	return &generated.ClientRoleBinding{ID: b.ID, ClientID: b.ClientID, RoleID: b.RoleID}
}

// clientAPIKeyFromEnt maps one ClientApiKey row to the domain value.
func clientAPIKeyFromEnt(e *generated.ClientApiKey) domain.ClientApiKey {
	if e == nil {
		return domain.ClientApiKey{}
	}
	out := domain.ClientApiKey{
		ID:          e.ID,
		ClientID:    e.ClientID,
		Name:        e.Name,
		Prefix:      e.Prefix,
		Last4:       e.Last4,
		KeyHash:     e.KeyHash,
		Status:      domain.ClientApiKeyStatus(e.Status),
		Rotation:    e.Rotation,
		FailedCount: e.FailedCount,
	}
	if e.ExpiresAt != nil {
		t := e.ExpiresAt.UTC()
		out.ExpiresAt = &t
	}
	if e.BackoffUntil != nil {
		out.BackoffUntil = e.BackoffUntil.UTC()
	}
	return out
}

// clientAPIKeyToEnt maps a domain ClientApiKey to an insertable row.
func clientAPIKeyToEnt(k domain.ClientApiKey) *generated.ClientApiKey {
	out := &generated.ClientApiKey{
		ID:          k.ID,
		ClientID:    k.ClientID,
		Name:        k.Name,
		Prefix:      k.Prefix,
		Last4:       k.Last4,
		KeyHash:     k.KeyHash,
		Status:      string(k.Status),
		Rotation:    k.Rotation,
		FailedCount: k.FailedCount,
	}
	if k.ExpiresAt != nil {
		t := k.ExpiresAt.UTC()
		out.ExpiresAt = &t
	}
	if !k.BackoffUntil.IsZero() {
		t := k.BackoffUntil.UTC()
		out.BackoffUntil = &t
	}
	return out
}

// clientJWTMappingFromEnt maps one ClientJwtIdentityMapping row.
func clientJWTMappingFromEnt(e *generated.ClientJwtIdentityMapping) domain.ClientJwtIdentityMapping {
	if e == nil {
		return domain.ClientJwtIdentityMapping{}
	}
	return domain.ClientJwtIdentityMapping{
		ID:         e.ID,
		Issuer:     e.Issuer,
		Subject:    e.Subject,
		ClientID:   e.ClientID,
		ConfigName: e.ConfigName,
	}
}

// clientJWTMappingToEnt maps a domain ClientJwtIdentityMapping to a row.
func clientJWTMappingToEnt(m domain.ClientJwtIdentityMapping) *generated.ClientJwtIdentityMapping {
	configName := m.ConfigName
	if configName == "" {
		configName = domain.DefaultClientJWTConfigName
	}
	return &generated.ClientJwtIdentityMapping{
		ID:         m.ID,
		Issuer:     m.Issuer,
		Subject:    m.Subject,
		ClientID:   m.ClientID,
		ConfigName: configName,
	}
}

// toolPolicyFromEnt maps one ToolPolicy row to the domain value.
func toolPolicyFromEnt(e *generated.ToolPolicy) domain.ToolPolicy {
	if e == nil {
		return domain.ToolPolicy{}
	}
	return domain.ToolPolicy{
		ToolID:                e.ToolID,
		RiskLevel:             domain.RiskLevel(e.RiskLevel),
		AllowRoles:            cloneStrings(e.AllowRoles),
		AllowClientIDs:        cloneStrings(e.AllowClientIds),
		DenyClientIDs:         cloneStrings(e.DenyClientIds),
		AllowAllAuthenticated: e.AllowAllAuthenticated,
		RateLimitPerMinute:    e.RateLimitPerMinute,
		ConfirmationRequired:  e.ConfirmationRequired,
		PolicyVersion:         e.PolicyVersion,
		Source:                domain.ToolPolicySource(e.Source),
		UpdatedAt:             e.UpdatedAt.UTC(),
	}
}

// toolPolicyToEnt maps a domain ToolPolicy to an insertable/updatable row.
func toolPolicyToEnt(id string, p domain.ToolPolicy) *generated.ToolPolicy {
	// id is generated by the repository (newRepoID) and passed in; the domain
	// has no ToolPolicy ID.
	out := &generated.ToolPolicy{
		ToolID:                p.ToolID,
		RiskLevel:             string(p.RiskLevel),
		AllowRoles:            nonNilStrings(p.AllowRoles),
		AllowClientIds:        nonNilStrings(p.AllowClientIDs),
		DenyClientIds:         nonNilStrings(p.DenyClientIDs),
		AllowAllAuthenticated: p.AllowAllAuthenticated,
		RateLimitPerMinute:    p.RateLimitPerMinute,
		ConfirmationRequired:  p.ConfirmationRequired,
		PolicyVersion:         p.PolicyVersion,
		Source:                string(p.Source),
		UpdatedAt:             p.UpdatedAt.UTC(),
	}
	out.ID = id
	return out
}

// credentialFromEnt maps one Credential row to the domain value.
func credentialFromEnt(e *generated.Credential) domain.Credential {
	if e == nil {
		return domain.Credential{}
	}
	out := domain.Credential{
		ID:            e.ID,
		Name:          e.Name,
		Type:          domain.CredentialType(e.Type),
		HeaderName:    e.HeaderName,
		Status:        domain.CredentialStatus(e.Status),
		ActiveVersion: e.ActiveVersion,
		CreatedAt:     e.CreatedAt.UTC(),
		UpdatedAt:     e.UpdatedAt.UTC(),
	}
	if e.LastUsedAt != nil {
		out.LastUsedAt = e.LastUsedAt.UTC()
	}
	return out
}

// credentialToEnt maps a domain Credential to a row. The Type column is
// immutable; callers must never mutate an existing row's type.
func credentialToEnt(c domain.Credential) *generated.Credential {
	out := &generated.Credential{
		ID:            c.ID,
		Name:          c.Name,
		Type:          string(c.Type),
		HeaderName:    c.HeaderName,
		Status:        string(c.Status),
		ActiveVersion: c.ActiveVersion,
		CreatedAt:     c.CreatedAt.UTC(),
		UpdatedAt:     c.UpdatedAt.UTC(),
	}
	if !c.LastUsedAt.IsZero() {
		t := c.LastUsedAt.UTC()
		out.LastUsedAt = &t
	}
	return out
}

// credentialVersionFromEnt maps one CredentialVersion row.
func credentialVersionFromEnt(e *generated.CredentialVersion) domain.CredentialVersion {
	if e == nil {
		return domain.CredentialVersion{}
	}
	return domain.CredentialVersion{
		CredentialID: e.CredentialID,
		Version:      e.Version,
		Ciphertext:   cloneBytes(e.Ciphertext),
		Nonce:        cloneBytes(e.Nonce),
		CreatedAt:    e.CreatedAt.UTC(),
	}
}

// credentialVersionToEnt maps a domain CredentialVersion to an insertable row.
// id is generated by the repository (newRepoID) and passed in.
func credentialVersionToEnt(id string, v domain.CredentialVersion) *generated.CredentialVersion {
	out := &generated.CredentialVersion{
		CredentialID: v.CredentialID,
		Version:      v.Version,
		Ciphertext:   cloneBytes(v.Ciphertext),
		Nonce:        cloneBytes(v.Nonce),
		CreatedAt:    v.CreatedAt.UTC(),
	}
	out.ID = id
	return out
}

// auditEventFromEnt maps one AuditEvent row to the domain value.
func auditEventFromEnt(e *generated.AuditEvent) domain.AuditEvent {
	if e == nil {
		return domain.AuditEvent{}
	}
	out := domain.AuditEvent{
		AuditID:              e.ID,
		OccurredAt:           e.OccurredAt.UTC(),
		ActorType:            domain.AuditActorType(e.ActorType),
		ActorID:              e.ActorID,
		Action:               e.Action,
		ResourceType:         e.ResourceType,
		ResourceID:           e.ResourceID,
		Outcome:              domain.AuditOutcome(e.Outcome),
		ReasonCode:           e.ReasonCode,
		PolicyVersion:        cloneInt64Ptr(e.PolicyVersion),
		ConfirmationRequired: cloneBoolPtr(e.ConfirmationRequired),
		Test:                 e.Test,
		SourceIP:             e.SourceIP,
		UserAgent:            e.UserAgent,
		CorrelationID:        e.CorrelationID,
		Details:              cloneStringAnyMap(e.Details),
	}
	if e.UserIdentity != nil {
		identity := *e.UserIdentity
		out.UserIdentity = &identity
	}
	return out
}

// auditEventToEnt maps a domain AuditEvent to an insertable row. The domain id
// maps to the storage column audit_id (the schema's id field uses
// StorageKey("audit_id")).
func auditEventToEnt(e domain.AuditEvent) *generated.AuditEvent {
	return &generated.AuditEvent{
		ID:                   e.AuditID,
		OccurredAt:           e.OccurredAt.UTC(),
		ActorType:            string(e.ActorType),
		ActorID:              e.ActorID,
		Action:               e.Action,
		ResourceType:         e.ResourceType,
		ResourceID:           e.ResourceID,
		Outcome:              string(e.Outcome),
		ReasonCode:           e.ReasonCode,
		PolicyVersion:        cloneInt64Ptr(e.PolicyVersion),
		ConfirmationRequired: cloneBoolPtr(e.ConfirmationRequired),
		Test:                 e.Test,
		UserIdentity:         cloneStringPtr(e.UserIdentity),
		SourceIP:             e.SourceIP,
		UserAgent:            e.UserAgent,
		CorrelationID:        e.CorrelationID,
		Details:              cloneStringAnyMap(e.Details),
	}
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return append([]string(nil), in...)
}

func cloneInt64Ptr(in *int64) *int64 {
	if in == nil {
		return nil
	}
	v := *in
	return &v
}

func cloneBoolPtr(in *bool) *bool {
	if in == nil {
		return nil
	}
	v := *in
	return &v
}

func cloneStringPtr(in *string) *string {
	if in == nil {
		return nil
	}
	v := *in
	return &v
}
