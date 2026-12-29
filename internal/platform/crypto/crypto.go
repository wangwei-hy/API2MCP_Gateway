// Package crypto 提供 v0.3 的密码学底座：Argon2id 口令哈希、AES-256-GCM 凭证
// 加密（96-bit nonce + AAD）、SHA-256 摘要与恒定时间比较（REQ-0301/0302/0303、
// ADR-0021/0022/0025）。
//
// 本包不会打印、记录、返回明文口令、密钥或凭证值；错误只说明失败原因，不
// 携带任何材料。所有函数均为纯函数，可并发安全使用（无包级可变状态）。
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameter bounds (config-logging-v0.3.md §1, G-10 / OWASP minimum).
const (
	MinMemoryKiB   = 19456 // 19 MiB
	MinIterations  = 2
	MinParallelism = 1

	// SaltLength, KeyLength and DigestLength are frozen encoding sizes.
	SaltLength   = 16
	KeyLength    = 32
	nonceLength  = 12 // 96-bit GCM nonce
	masterKeyLen = 32
)

// 密码学错误。它们不携带任何材料，可安全记录。
var (
	// ErrInvalidParameters reports Argon2id parameters below the frozen minimum.
	ErrInvalidParameters = errors.New("crypto: argon2id parameters below the minimum")
	// ErrMalformedHash reports an encoded hash that does not follow the
	// project's Argon2id encoding form.
	ErrMalformedHash = errors.New("crypto: malformed password hash")
	// ErrInvalidMasterKey reports a master key that is not 32 bytes.
	ErrInvalidMasterKey = errors.New("crypto: credential master key must be 32 bytes")
	// ErrDecrypt reports authentication/decryption failure (wrong key, nonce
	// or AAD, or tampered ciphertext).
	ErrDecrypt = errors.New("crypto: credential decryption failed")
	// ErrEmptyPlaintext reports an empty credential secret.
	ErrEmptyPlaintext = errors.New("crypto: plaintext must not be empty")
)

// Argon2Params holds Argon2id cost parameters.
type Argon2Params struct {
	MemoryKiB   uint32
	Iterations  uint32
	Parallelism uint8
}

// DefaultArgon2Params returns the contractual minimum (19 MiB / 2 / 1).
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{MemoryKiB: MinMemoryKiB, Iterations: MinIterations, Parallelism: MinParallelism}
}

// Validate rejects parameters below the frozen minimum.
func (p Argon2Params) Validate() error {
	if p.MemoryKiB < MinMemoryKiB || p.Iterations < MinIterations || p.Parallelism < MinParallelism {
		return ErrInvalidParameters
	}
	return nil
}

// HashPassword derives an Argon2id hash and returns the encoded form
// "$argon2id$v=19$m=<kib>,t=<iter>,p=<par>$<base64-salt>$<base64-key>".
// The plaintext is never stored or logged.
func HashPassword(password string, params Argon2Params) (string, error) {
	if err := params.Validate(); err != nil {
		return "", err
	}
	salt := make([]byte, SaltLength)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", fmt.Errorf("crypto: salt generation failed: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, params.Iterations, params.MemoryKiB, params.Parallelism, KeyLength)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, params.MemoryKiB, params.Iterations, params.Parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// VerifyPassword reports whether password matches encodedHash. It uses
// constant-time comparison and returns false (with no error) for a
// non-matching password. A malformed hash returns ErrMalformedHash.
func VerifyPassword(encodedHash, password string) (bool, error) {
	params, salt, want, err := decodeHash(encodedHash)
	if err != nil {
		return false, err
	}
	got := argon2.IDKey([]byte(password), salt, params.Iterations, params.MemoryKiB, params.Parallelism, uint32(len(want)))
	return ConstantTimeEqual(got, want), nil
}

// InspectHash returns the Argon2id parameters of an encoded hash. It lets
// callers reject stored hashes weaker than the current minimum (T-0301-11).
func InspectHash(encodedHash string) (Argon2Params, error) {
	params, _, _, err := decodeHash(encodedHash)
	return params, err
}

func decodeHash(encodedHash string) (Argon2Params, []byte, []byte, error) {
	parts := strings.Split(encodedHash, "$")
	// "", "argon2id", "v=19", "m=..,t=..,p=..", salt, key
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return Argon2Params{}, nil, nil, ErrMalformedHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return Argon2Params{}, nil, nil, ErrMalformedHash
	}
	var params Argon2Params
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &params.MemoryKiB, &params.Iterations, &params.Parallelism); err != nil {
		return Argon2Params{}, nil, nil, ErrMalformedHash
	}
	if err := params.Validate(); err != nil {
		return Argon2Params{}, nil, nil, err
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) != SaltLength {
		return Argon2Params{}, nil, nil, ErrMalformedHash
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) != KeyLength {
		return Argon2Params{}, nil, nil, ErrMalformedHash
	}
	return params, salt, key, nil
}

// Cipher encrypts and decrypts credential secrets with AES-256-GCM. Each
// encryption uses a fresh 96-bit nonce; callers must supply the per-version
// AAD (domain.CredentialAAD) so a ciphertext cannot be moved across versions.
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher builds an AES-256-GCM cipher from a 32-byte master key.
func NewCipher(masterKey []byte) (*Cipher, error) {
	if len(masterKey) != masterKeyLen {
		return nil, ErrInvalidMasterKey
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, ErrInvalidMasterKey
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrInvalidMasterKey
	}
	if aead.NonceSize() != nonceLength {
		return nil, ErrInvalidMasterKey
	}
	return &Cipher{aead: aead}, nil
}

// Encrypt returns (ciphertext, nonce). A fresh random nonce is generated for
// every call.
func (c *Cipher) Encrypt(plaintext, aad []byte) ([]byte, []byte, error) {
	if c == nil || c.aead == nil {
		return nil, nil, ErrInvalidMasterKey
	}
	if len(plaintext) == 0 {
		return nil, nil, ErrEmptyPlaintext
	}
	nonce := make([]byte, nonceLength)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, fmt.Errorf("crypto: nonce generation failed: %w", err)
	}
	return c.aead.Seal(nil, nonce, plaintext, aad), nonce, nil
}

// Decrypt authenticates and decrypts ciphertext. Any mismatch of nonce or
// AAD, or tampering, returns ErrDecrypt.
func (c *Cipher) Decrypt(ciphertext, nonce, aad []byte) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, ErrInvalidMasterKey
	}
	if len(nonce) != nonceLength {
		return nil, ErrDecrypt
	}
	plaintext, err := c.aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return plaintext, nil
}

// SHA256 returns the SHA-256 digest of data.
func SHA256(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

// SHA256Hex returns the lower-case hex SHA-256 digest.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ConstantTimeEqual compares two byte slices in constant time relative to
// their contents. A length mismatch returns false.
func ConstantTimeEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}

// ConstantTimeEqualString compares two strings in constant time.
func ConstantTimeEqualString(a, b string) bool {
	return ConstantTimeEqual([]byte(a), []byte(b))
}
