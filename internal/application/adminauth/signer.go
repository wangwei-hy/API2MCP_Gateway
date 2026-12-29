// AdminJWTSigner 把 platform/jwtverify 适配为 adminauth.TokenSigner
// （REQ-0301 FR-0301-7、jwt-static-v0.3.md §1.1/§3、T-V03-08）。
//
// 本文件放在 adminauth 包内，因此只依赖 platform/jwtverify 的类型化接口，
// 不导入 adapter 或 http。

package adminauth

import (
	"context"
	"errors"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
)

// TokenVerifier is the minimal verification surface adminauth needs.
type TokenVerifier interface {
	Verify(rawToken string) (Claims, error)
}

// Claims is the verified admin JWT claim subset adminauth consumes.
type Claims struct {
	Subject   string
	Version   int64
	ExpiresIn int
}

// jwtAdapter wraps a signer function and a verifier so the use case stays
// adapter-free and easily testable.
type jwtAdapter struct {
	sign   func(ctx context.Context, subject string, ver int64) (SignedToken, error)
	verify func(ctx context.Context, rawToken string) (ports.TokenClaims, error)
}

// Sign issues one admin JWT.
func (a jwtAdapter) Sign(ctx context.Context, subject string, ver int64) (SignedToken, error) {
	if a.sign == nil {
		return SignedToken{}, errors.New("adminauth: no admin JWT signer configured")
	}
	return a.sign(ctx, subject, ver)
}

// Verify validates one admin JWT.
func (a jwtAdapter) Verify(ctx context.Context, rawToken string) (ports.TokenClaims, error) {
	if a.verify == nil {
		return ports.TokenClaims{}, errors.New("adminauth: no admin JWT verifier configured")
	}
	return a.verify(ctx, rawToken)
}

// NewTokenSignerOption is the constructor input for the jwtverify adapter.
type NewTokenSignerOption struct {
	// SignFunc signs (subject, ver) into a token; nil disables signing.
	SignFunc func(ctx context.Context, subject string, ver int64) (SignedToken, error)
	// VerifyFunc verifies a raw token; nil disables verification.
	VerifyFunc func(ctx context.Context, rawToken string) (ports.TokenClaims, error)
}

// NewTokenSigner builds a TokenSigner from injectable functions. The composition
// root wires these to platform/jwtverify (Signing/Verify with Clock injection).
func NewTokenSigner(opts NewTokenSignerOption) TokenSigner {
	return jwtAdapter{sign: opts.SignFunc, verify: opts.VerifyFunc}
}

// SignWithVerifier signs an admin JWT with a jwtverify.Signing-capable verifier,
// carrying the TTL as expires_in. It is the standard wiring used by main.
func SignWithVerifier(ctx context.Context, signer func(ctx context.Context, subject string, ver int64, now time.Time) (string, int, error), clock ports.Clock, subject string, ver int64) (SignedToken, error) {
	now := time.Now().UTC()
	if clock != nil {
		now = clock.Now().UTC()
	}
	token, expiresIn, err := signer(ctx, subject, ver, now)
	if err != nil {
		return SignedToken{}, err
	}
	return SignedToken{Token: token, ExpiresIn: expiresIn}, nil
}
