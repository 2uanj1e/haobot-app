package apns

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
)

// Seal encrypts a push's contents for one phone with that phone's 32-byte key.
// The result is base64(12-byte nonce ‖ AES-256-GCM ciphertext ‖ 16-byte tag),
// with no additional data, which the app opens with CryptoKit's AES.GCM.
func Seal(key, plain []byte) (string, error) {
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return sealWith(key, nonce, plain)
}

func sealWith(key, nonce, plain []byte) (string, error) {
	if len(key) != 32 {
		return "", errors.New("推送加密密钥应为 32 字节")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	sealed := gcm.Seal(append([]byte(nil), nonce...), nonce, plain, nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}
