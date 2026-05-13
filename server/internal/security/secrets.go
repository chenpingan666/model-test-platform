package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const RedactionMarker = "[REDACTED]"

var (
	errInvalidKey = errors.New("encryption key must be 32 bytes after decoding")

	secretFieldNames = map[string]struct{}{
		"api_key": {}, "apikey": {}, "access_token": {}, "authorization": {},
		"bearer": {}, "client_secret": {}, "credential": {}, "credentials": {},
		"gemini_api_key": {}, "key": {}, "key_material": {}, "password": {},
		"private_key": {}, "refresh_token": {}, "secret": {}, "token": {},
	}

	bearerRE = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	skRE     = regexp.MustCompile(`\b(sk|tk|pk)-[A-Za-z0-9][A-Za-z0-9._-]{12,}\b`)
	geminiRE = regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{20,}\b`)
)

type EncryptedSecret struct {
	Nonce      []byte
	Ciphertext []byte
}

type SecretCipher struct {
	aead cipher.AEAD
}

func NewSecretCipher(rawKey []byte) (*SecretCipher, error) {
	key := normalizeKey(rawKey)
	if len(key) != 32 {
		return nil, errInvalidKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretCipher{aead: aead}, nil
}

func NewSecretCipherFromString(value string) (*SecretCipher, error) {
	return NewSecretCipher([]byte(value))
}

func (c *SecretCipher) Encrypt(plaintext string, aad []byte) (EncryptedSecret, error) {
	if c == nil || c.aead == nil {
		return EncryptedSecret{}, errors.New("secret cipher is not initialized")
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return EncryptedSecret{}, err
	}
	return EncryptedSecret{
		Nonce:      nonce,
		Ciphertext: c.aead.Seal(nil, nonce, []byte(plaintext), aad),
	}, nil
}

func (c *SecretCipher) Decrypt(secret EncryptedSecret, aad []byte) (string, error) {
	if c == nil || c.aead == nil {
		return "", errors.New("secret cipher is not initialized")
	}
	plaintext, err := c.aead.Open(nil, secret.Nonce, secret.Ciphertext, aad)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

func Fingerprint(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func DisplayParts(secret string) (prefix string, suffix string) {
	if secret == "" {
		return "", ""
	}
	if len(secret) <= 8 {
		return secret[:min(len(secret), 2)], secret[max(0, len(secret)-2):]
	}
	return secret[:4], secret[len(secret)-4:]
}

func RedactString(value string) string {
	if value == "" {
		return value
	}
	value = bearerRE.ReplaceAllString(value, "Bearer "+RedactionMarker)
	value = skRE.ReplaceAllString(value, RedactionMarker)
	value = geminiRE.ReplaceAllString(value, RedactionMarker)
	return value
}

func RedactHeaders(headers map[string]string) map[string]string {
	out := make(map[string]string, len(headers))
	for key, value := range headers {
		if IsSecretField(key) {
			out[key] = RedactionMarker
			continue
		}
		out[key] = RedactString(value)
	}
	return out
}

func RedactMap(input map[string]any) map[string]any {
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = redactValue(key, value)
	}
	return out
}

func IsSecretField(name string) bool {
	normalized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(name, "-", "_"), " ", "_"))
	_, ok := secretFieldNames[normalized]
	if ok || strings.Contains(normalized, "secret") || strings.Contains(normalized, "api_key") || strings.Contains(normalized, "credential") {
		return true
	}
	return strings.Contains(normalized, "token") && !strings.HasSuffix(normalized, "_tokens")
}

func RedactedDisplay(prefix, suffix string) string {
	switch {
	case prefix == "" && suffix == "":
		return RedactionMarker
	case suffix == "":
		return fmt.Sprintf("%s...%s", prefix, RedactionMarker)
	case prefix == "":
		return fmt.Sprintf("%s...%s", RedactionMarker, suffix)
	default:
		return fmt.Sprintf("%s...%s...%s", prefix, RedactionMarker, suffix)
	}
}

func redactValue(key string, value any) any {
	if IsSecretField(key) {
		return RedactionMarker
	}
	switch typed := value.(type) {
	case string:
		return RedactString(typed)
	case map[string]any:
		return RedactMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactValue("", item)
		}
		return out
	default:
		return value
	}
}

func normalizeKey(raw []byte) []byte {
	if len(raw) == 32 {
		return raw
	}
	text := strings.TrimSpace(string(raw))
	if decoded, err := base64.StdEncoding.DecodeString(text); err == nil && len(decoded) == 32 {
		return decoded
	}
	if decoded, err := hex.DecodeString(text); err == nil && len(decoded) == 32 {
		return decoded
	}
	return raw
}
