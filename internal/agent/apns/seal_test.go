package apns

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

type sealVector struct {
	Key, Nonce, Plain, Sealed string
}

func loadSealVector(t *testing.T) (key, nonce []byte, v sealVector) {
	t.Helper()
	raw, err := os.ReadFile("testdata/seal-vector.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if key, err = hex.DecodeString(v.Key); err != nil {
		t.Fatal(err)
	}
	if nonce, err = hex.DecodeString(v.Nonce); err != nil {
		t.Fatal(err)
	}
	return key, nonce, v
}

func openSealed(t *testing.T, key []byte, sealed string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		t.Fatalf("sealed text too short: %d bytes", len(raw))
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(plain)
}

// TestSealVector pins the wire format the app decrypts: base64(nonce ‖ ciphertext ‖ tag).
func TestSealVector(t *testing.T) {
	key, nonce, v := loadSealVector(t)
	got, err := sealWith(key, nonce, []byte(v.Plain))
	if err != nil {
		t.Fatal(err)
	}
	if got != v.Sealed {
		t.Fatalf("sealWith = %s, want %s", got, v.Sealed)
	}

	first, err := Seal(key, []byte(v.Plain))
	if err != nil {
		t.Fatal(err)
	}
	second, err := Seal(key, []byte(v.Plain))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("two seals of the same text were identical; the nonce is not fresh")
	}
	for _, sealed := range []string{first, second} {
		if plain := openSealed(t, key, sealed); plain != v.Plain {
			t.Fatalf("opened %q, want %q", plain, v.Plain)
		}
	}
}

func TestSealRejectsBadKey(t *testing.T) {
	for _, size := range []int{0, 16, 31, 33} {
		if _, err := Seal(make([]byte, size), []byte("x")); err == nil {
			t.Errorf("Seal accepted a %d-byte key", size)
		}
	}
}
