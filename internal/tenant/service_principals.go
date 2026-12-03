package tenant

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
)

// ServiceCredentialInput registers a public key (SubjectPublicKeyInfo DER,
// standard base64 in JSON). The private key never reaches the Framework.
type ServiceCredentialInput struct {
	Algorithm string `json:"algorithm"`
	PublicKey []byte `json:"public_key"`
}

func (c ServiceCredentialInput) Valid() bool {
	_, err := identity.ParseServicePublicKey(c.Algorithm, c.PublicKey)
	return err == nil
}

// ServicePrincipalInput is the ADR070 creation request. The client chooses the
// principal identifier so an uncertain outcome can be reconciled by listing.
type ServicePrincipalInput struct {
	ID         string                  `json:"principal_id"`
	Name       string                  `json:"name"`
	Role       string                  `json:"role"`
	ExpiresAt  *time.Time              `json:"expires_at"`
	Grants     []identity.ServiceGrant `json:"allow"`
	Credential ServiceCredentialInput  `json:"credential"`
}

func (in ServicePrincipalInput) Valid() bool {
	if !ValidID(in.ID) || in.ID == "00000000-0000-0000-0000-000000000000" ||
		strings.TrimSpace(in.Name) != in.Name || in.Name == "" || len(in.Name) > 200 || !utf8.ValidString(in.Name) ||
		strings.IndexFunc(in.Name, func(r rune) bool { return r < ' ' || r == 127 }) >= 0 ||
		!ValidRole(in.Role) || in.Role == "owner" || !identity.ValidServiceGrants(in.Grants) || !in.Credential.Valid() {
		return false
	}
	return in.ExpiresAt == nil || in.ExpiresAt.Nanosecond()%1000 == 0 && in.ExpiresAt.UTC().Year() >= 1 && in.ExpiresAt.UTC().Year() <= 9999
}

// ServiceRotation registers a new key. ExpectedCredentialID is the current
// credential (nil when none is current); OverlapSeconds keeps the previous key
// valid for that long (0 revokes it immediately).
type ServiceRotation struct {
	ExpectedCredentialID string
	Credential           ServiceCredentialInput
	OverlapSeconds       int
}

type ServiceCredentialSummary struct {
	ID        string     `json:"credential_id"`
	Algorithm string     `json:"algorithm"`
	KeySHA256 string     `json:"key_sha256"`
	CreatedAt time.Time  `json:"created_at"`
	RetiresAt *time.Time `json:"retires_at"`
}

// ServicePrincipalSummary never contains key material beyond the public fingerprint.
type ServicePrincipalSummary struct {
	ID          string                     `json:"principal_id"`
	Name        string                     `json:"name"`
	Role        string                     `json:"role"`
	RoleVersion int64                      `json:"role_version"`
	ExpiresAt   *time.Time                 `json:"expires_at"`
	Enabled     bool                       `json:"enabled"`
	Grants      []identity.ServiceGrant    `json:"allow"`
	CreatedBy   string                     `json:"created_by"`
	CreatedAt   time.Time                  `json:"created_at"`
	ChangedBy   string                     `json:"changed_by"`
	ChangedAt   time.Time                  `json:"changed_at"`
	Credentials []ServiceCredentialSummary `json:"credentials"`
}

type ServicePrincipalPage struct {
	Principals []ServicePrincipalSummary `json:"service_principals"`
	Next       string                    `json:"next,omitempty"`
}

// ServicePrincipals is the tenant owner/admin directory (checked again in SQL).
func (Store) ServicePrincipals(ctx context.Context, q postgres.Executor, access Access, after string) (ServicePrincipalPage, error) {
	if !ValidID(access.actor) || !ValidID(access.tenant) {
		return ServicePrincipalPage{}, ErrDenied
	}
	return servicePrincipalPage(ctx, q, access.tenant, after)
}

// OperatorServicePrincipals is the support view for the operator database role.
func (Store) OperatorServicePrincipals(ctx context.Context, q postgres.Executor, tenantID, after string) (ServicePrincipalPage, error) {
	if err := operatorTenant(ctx, q, tenantID, false); err != nil {
		return ServicePrincipalPage{}, err
	}
	return servicePrincipalPage(ctx, q, tenantID, after)
}

func servicePrincipalPage(ctx context.Context, q postgres.Executor, tenantID, after string) (ServicePrincipalPage, error) {
	const pageSize = 100
	page := ServicePrincipalPage{Principals: []ServicePrincipalSummary{}}
	if after != "" && !ValidID(after) {
		return page, ErrDenied
	}
	rows, err := q.QueryContext(ctx, `SELECT principal_id,name,role,role_version,expires_at,enabled,created_by,created_at,changed_by,changed_at,grants,credentials
		FROM iam.list_service_principals($1,NULLIF($2,'')::uuid)`, tenantID, after)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var p ServicePrincipalSummary
		var allow, credentials []byte
		if err = rows.Scan(&p.ID, &p.Name, &p.Role, &p.RoleVersion, &p.ExpiresAt, &p.Enabled, &p.CreatedBy, &p.CreatedAt, &p.ChangedBy, &p.ChangedAt, &allow, &credentials); err != nil {
			return page, err
		}
		if len(page.Principals) == pageSize {
			page.Next = page.Principals[pageSize-1].ID
			break
		}
		if err = json.Unmarshal(allow, &p.Grants); err != nil {
			return page, err
		}
		if err = json.Unmarshal(credentials, &p.Credentials); err != nil {
			return page, err
		}
		page.Principals = append(page.Principals, p)
	}
	return page, rows.Err()
}

// CreateServicePrincipal returns the initial credential identifier. The SQL
// port re-checks live administrator authority, the role bound and the seat cap.
func (Store) CreateServicePrincipal(ctx context.Context, q postgres.Executor, access Access, in ServicePrincipalInput, roleVersion int64) (string, error) {
	if !ValidID(access.actor) || !ValidID(access.tenant) || !in.Valid() {
		return "", ErrDenied
	}
	grants, err := json.Marshal(in.Grants)
	if err != nil {
		return "", err
	}
	var id string
	err = q.QueryRowContext(ctx, `SELECT iam.create_service_principal($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9)`,
		access.tenant, in.ID, in.Name, in.Role, roleVersion, in.ExpiresAt, grants, in.Credential.Algorithm, in.Credential.PublicKey).Scan(&id)
	return id, err
}

// RotateServiceCredential returns the new credential identifier.
func (Store) RotateServiceCredential(ctx context.Context, q postgres.Executor, access Access, principal string, in ServiceRotation) (string, error) {
	if !ValidID(principal) || in.ExpectedCredentialID != "" && !ValidID(in.ExpectedCredentialID) || !in.Credential.Valid() || in.OverlapSeconds < 0 || in.OverlapSeconds > 86400 {
		return "", ErrDenied
	}
	return changeServicePrincipal(ctx, q, access, principal, "rotate", in.ExpectedCredentialID, in.Credential.Algorithm, in.Credential.PublicKey, in.OverlapSeconds)
}

// RevokeServiceCredential is idempotent for an already revoked credential.
func (Store) RevokeServiceCredential(ctx context.Context, q postgres.Executor, access Access, principal, credential string) error {
	if !ValidID(principal) || !ValidID(credential) {
		return ErrDenied
	}
	_, err := changeServicePrincipal(ctx, q, access, principal, "revoke", credential, "", nil, 0)
	return err
}

// DisableServicePrincipal is permanent and idempotent; it frees the seat.
func (Store) DisableServicePrincipal(ctx context.Context, q postgres.Executor, access Access, principal string) error {
	if !ValidID(principal) {
		return ErrDenied
	}
	_, err := changeServicePrincipal(ctx, q, access, principal, "disable", "", "", nil, 0)
	return err
}

func changeServicePrincipal(ctx context.Context, q postgres.Executor, access Access, id, operation, key, algorithm string, der []byte, overlap int) (string, error) {
	if !ValidID(access.actor) || !ValidID(access.tenant) {
		return "", ErrDenied
	}
	var result sql.NullString
	err := q.QueryRowContext(ctx, `SELECT iam.change_service_principal($1,$2,$3,NULLIF($4,'')::uuid,NULLIF($5,''),$6,$7)`,
		access.tenant, id, operation, key, algorithm, der, overlap).Scan(&result)
	if err != nil {
		return "", err
	}
	if !result.Valid {
		return "", sql.ErrNoRows
	}
	return result.String, nil
}
