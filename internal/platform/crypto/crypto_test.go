package crypto

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestArgon2idMinimumAndRoundTrip(t *testing.T) {
	if err := DefaultArgon2Params().Validate(); err != nil {
		t.Fatalf("default params rejected: %v", err)
	}
	for _, bad := range []Argon2Params{
		{MemoryKiB: 19455, Iterations: 2, Parallelism: 1},
		{MemoryKiB: 19456, Iterations: 1, Parallelism: 1},
		{MemoryKiB: 19456, Iterations: 2, Parallelism: 0},
	} {
		if err := bad.Validate(); err == nil {
			t.Fatalf("params %+v should be rejected", bad)
		}
	}

	sentinel := strings.TrimSpace(os.Getenv("SENTINEL_PASSWORD"))
	if sentinel == "" {
		sentinel = "SENTINEL_PASSWORD_V03"
	}
	hash, err := HashPassword(sentinel, DefaultArgon2Params())
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if strings.Contains(hash, sentinel) {
		t.Fatal("encoded hash must not contain the plaintext")
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected encoded hash prefix: %s", hash[:min(len(hash), 40)])
	}
	ok, err := VerifyPassword(hash, sentinel)
	if err != nil || !ok {
		t.Fatalf("VerifyPassword(correct) = (%v,%v), want (true,nil)", ok, err)
	}
	ok, err = VerifyPassword(hash, sentinel+"x")
	if err != nil || ok {
		t.Fatalf("VerifyPassword(wrong) = (%v,%v), want (false,nil)", ok, err)
	}
	params, err := InspectHash(hash)
	if err != nil || params.MemoryKiB != MinMemoryKiB || params.Iterations != MinIterations {
		t.Fatalf("InspectHash = (%+v,%v)", params, err)
	}

	// A hash produced with weaker parameters cannot masquerade as compliant.
	weak := "$argon2id$v=19$m=1024,t=1,p=1$c2FsdHNhbHRzYWx0c2E$a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2V5a2U"
	if _, err := InspectHash(weak); err == nil {
		t.Fatal("weak parameters must be rejected on inspect")
	}
	if _, err := VerifyPassword("not-a-hash", "x"); err == nil {
		t.Fatal("malformed hash must be rejected")
	}

	// Two hashes of the same password differ (random salt).
	other, err := HashPassword(sentinel, DefaultArgon2Params())
	if err != nil {
		t.Fatalf("HashPassword second: %v", err)
	}
	if other == hash {
		t.Fatal("salt must make repeated hashes distinct")
	}
}

func TestCredentialCipherAADAndTamper(t *testing.T) {
	master := bytes.Repeat([]byte{7}, 32)
	c, err := NewCipher(master)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	if _, err := NewCipher(bytes.Repeat([]byte{7}, 31)); err == nil {
		t.Fatal("short master key must be rejected")
	}

	plaintext := []byte("SENTINEL_V03_CRED_VALUE")
	aad := []byte("cred-1:3:bearer")
	ciphertext, nonce, err := c.Encrypt(plaintext, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if len(nonce) != 12 {
		t.Fatalf("nonce length = %d, want 12", len(nonce))
	}
	if bytes.Contains(ciphertext, plaintext) {
		t.Fatal("ciphertext must not contain plaintext")
	}
	got, err := c.Decrypt(ciphertext, nonce, aad)
	if err != nil || !bytes.Equal(got, plaintext) {
		t.Fatalf("Decrypt = (%q,%v)", got, err)
	}

	// A different AAD (cross-version move) must fail.
	if _, err := c.Decrypt(ciphertext, nonce, []byte("cred-1:4:bearer")); err == nil {
		t.Fatal("AAD mismatch must fail")
	}
	// Tampered ciphertext must fail.
	tampered := append([]byte(nil), ciphertext...)
	tampered[0] ^= 0xff
	if _, err := c.Decrypt(tampered, nonce, aad); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	// Wrong master key must fail.
	other, _ := NewCipher(bytes.Repeat([]byte{9}, 32))
	if _, err := other.Decrypt(ciphertext, nonce, aad); err == nil {
		t.Fatal("wrong key must fail")
	}
	if _, _, err := c.Encrypt(nil, aad); err == nil {
		t.Fatal("empty plaintext must be rejected")
	}
	// Fresh nonce per encryption.
	_, nonce2, _ := c.Encrypt(plaintext, aad)
	if bytes.Equal(nonce, nonce2) {
		t.Fatal("nonce must be unique per encryption")
	}
}

func TestSHA256AndConstantTimeEqual(t *testing.T) {
	if got := SHA256Hex([]byte("abc")); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("SHA256Hex(abc) = %s", got)
	}
	if !ConstantTimeEqual([]byte("abc"), []byte("abc")) {
		t.Fatal("equal values must compare equal")
	}
	if ConstantTimeEqual([]byte("abc"), []byte("abd")) {
		t.Fatal("different values must not compare equal")
	}
	if ConstantTimeEqual([]byte("abc"), []byte("ab")) {
		t.Fatal("different lengths must not compare equal")
	}
	if !ConstantTimeEqualString("token", "token") || ConstantTimeEqualString("token", "tokeN") {
		t.Fatal("ConstantTimeEqualString mismatch")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
