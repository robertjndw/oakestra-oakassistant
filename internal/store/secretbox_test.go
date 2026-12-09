package store

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func testBox(t *testing.T, fill byte) *SecretBox {
	t.Helper()
	b, err := NewSecretBox(bytes.Repeat([]byte{fill}, SecretKeyLen))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSecretBoxRoundTrip(t *testing.T) {
	box := testBox(t, 1)
	tests := []struct {
		name  string
		plain []byte
	}{
		{"short", []byte("sk-ooa-123")},
		{"pem", []byte("-----BEGIN RSA PRIVATE KEY-----\nMIIE...\n-----END RSA PRIVATE KEY-----\n")},
		{"binary", []byte{0, 1, 2, 255}},
		{"large", bytes.Repeat([]byte("x"), 64<<10)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sealed := box.Seal(tt.plain, "llm_endpoints.api_key:l_1")
			if !strings.HasPrefix(sealed, sealedPrefix) || bytes.Contains([]byte(sealed), tt.plain) {
				t.Fatalf("sealed = %.60q", sealed)
			}
			got, err := box.Open(sealed, "llm_endpoints.api_key:l_1")
			if err != nil || !bytes.Equal(got, tt.plain) {
				t.Fatalf("Open = %q, %v", got, err)
			}
		})
	}
}

func TestSecretBoxNonceIsFresh(t *testing.T) {
	box := testBox(t, 1)
	if a, b := box.Seal([]byte("same"), ""), box.Seal([]byte("same"), ""); a == b {
		t.Fatal("two seals of the same value are equal: nonce reused")
	}
}

func TestSecretBoxEmptyMeansUnset(t *testing.T) {
	box := testBox(t, 1)
	if s := box.Seal(nil, "x"); s != "" {
		t.Fatalf("Seal(nil) = %q, want empty", s)
	}
	if got, err := box.Open("", "x"); got != nil || err != nil {
		t.Fatalf("Open(\"\") = %q, %v", got, err)
	}
}

func TestSecretBoxRejects(t *testing.T) {
	box := testBox(t, 1)
	sealed := box.Seal([]byte("private key"), "connections.private_key:c_1")
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(sealed, sealedPrefix))
	if err != nil {
		t.Fatal(err)
	}
	flip := func(i int) string {
		b := bytes.Clone(raw)
		b[i] ^= 0x01
		return sealedPrefix + base64.RawStdEncoding.EncodeToString(b)
	}

	tests := []struct {
		name   string
		box    *SecretBox
		sealed string
		aad    string
	}{
		{"wrong key", testBox(t, 2), sealed, "connections.private_key:c_1"},
		{"wrong aad", box, sealed, "connections.private_key:c_2"},
		{"tampered ciphertext", box, flip(len(raw) - 1), "connections.private_key:c_1"},
		{"tampered nonce", box, flip(0), "connections.private_key:c_1"},
		{"truncated", box, sealed[:len(sealedPrefix)+10], "connections.private_key:c_1"},
		{"not base64", box, sealedPrefix + "!!!", "connections.private_key:c_1"},
		{"unknown version", box, "v9:" + strings.TrimPrefix(sealed, sealedPrefix), "connections.private_key:c_1"},
		{"plaintext", box, "private key", "connections.private_key:c_1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.box.Open(tt.sealed, tt.aad)
			if !errors.Is(err, ErrUnseal) || got != nil {
				t.Fatalf("Open = %q, %v; want ErrUnseal", got, err)
			}
		})
	}
}

func TestNewSecretBoxKeyLength(t *testing.T) {
	for _, n := range []int{0, 16, 24, 31, 33} {
		if _, err := NewSecretBox(make([]byte, n)); err == nil {
			t.Errorf("%d byte key accepted", n)
		}
	}
}
