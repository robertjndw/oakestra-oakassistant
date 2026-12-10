package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// SecretKeyLen is the key length SecretBox needs: AES-256.
const SecretKeyLen = 32

// sealedPrefix versions the sealed format, so a later key rotation or
// algorithm change can tell old values from new ones.
const sealedPrefix = "v1:"

// ErrUnseal is returned by Open for a value that was sealed with another key,
// with another associated data, or was altered. The cases are not told apart
// on purpose: AES-GCM cannot, and guessing would only mislead.
var ErrUnseal = errors.New("store: secret cannot be opened (wrong key, wrong context or tampered)")

// SecretBox encrypts the secret columns (GitHub App private keys, LLM API
// keys) with AES-256-GCM under OAS_SECRET_KEY. It is safe for concurrent use.
type SecretBox struct {
	aead cipher.AEAD
}

// NewSecretBox returns a box for a SecretKeyLen byte key.
func NewSecretBox(key []byte) (*SecretBox, error) {
	if len(key) != SecretKeyLen {
		return nil, fmt.Errorf("store: secret key is %d bytes, want %d", len(key), SecretKeyLen)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("store: secret key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("store: secret key: %w", err)
	}
	return &SecretBox{aead: aead}, nil
}

// Seal encrypts plaintext for a column. aad binds the value to where it is
// stored, for example "llm_endpoints.api_key:" + id, so a sealed value
// copied into another row or column fails to open there. Empty plaintext
// seals to "", the schema's "not set", so callers need no special case.
//
// A random 96-bit nonce per value is safe for far more values than this
// database will ever hold.
func (b *SecretBox) Seal(plaintext []byte, aad string) string {
	if len(plaintext) == 0 {
		return ""
	}
	nonce := make([]byte, b.aead.NonceSize(), b.aead.NonceSize()+len(plaintext)+b.aead.Overhead())
	// crypto/rand.Read never returns an error since Go 1.24.
	_, _ = rand.Read(nonce)
	out := b.aead.Seal(nonce, nonce, plaintext, []byte(aad))
	return sealedPrefix + base64.RawStdEncoding.EncodeToString(out)
}

// Open decrypts a value from Seal with the same aad. "" opens to nil.
func (b *SecretBox) Open(sealed, aad string) ([]byte, error) {
	if sealed == "" {
		return nil, nil
	}
	enc, ok := strings.CutPrefix(sealed, sealedPrefix)
	if !ok {
		return nil, fmt.Errorf("store: sealed secret has an unknown format: %w", ErrUnseal)
	}
	raw, err := base64.RawStdEncoding.DecodeString(enc)
	if err != nil || len(raw) < b.aead.NonceSize()+b.aead.Overhead() {
		return nil, fmt.Errorf("store: sealed secret is malformed: %w", ErrUnseal)
	}
	nonce, ct := raw[:b.aead.NonceSize()], raw[b.aead.NonceSize():]
	plain, err := b.aead.Open(nil, nonce, ct, []byte(aad))
	if err != nil {
		return nil, ErrUnseal
	}
	return plain, nil
}
