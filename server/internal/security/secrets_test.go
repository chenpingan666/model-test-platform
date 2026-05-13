package security

import (
	"strings"
	"testing"
)

func TestSecretCipherEncryptDecrypt(t *testing.T) {
	cipher, err := NewSecretCipher([]byte("12345678901234567890123456789012"))
	if err != nil {
		t.Fatalf("NewSecretCipher() error = %v", err)
	}

	secret, err := cipher.Encrypt("sk-test-secret", []byte("provider:1"))
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}
	if string(secret.Ciphertext) == "sk-test-secret" {
		t.Fatal("ciphertext contains plaintext")
	}

	got, err := cipher.Decrypt(secret, []byte("provider:1"))
	if err != nil {
		t.Fatalf("Decrypt() error = %v", err)
	}
	if got != "sk-test-secret" {
		t.Fatalf("Decrypt() = %q, want plaintext", got)
	}
	if _, err := cipher.Decrypt(secret, []byte("provider:2")); err == nil {
		t.Fatal("Decrypt() with different AAD succeeded")
	}
}

func TestRedactionHelpers(t *testing.T) {
	headers := RedactHeaders(map[string]string{
		"Authorization": "Bearer sk-test-secret123456",
		"X-Trace":       "visible",
	})
	if headers["Authorization"] != RedactionMarker {
		t.Fatalf("Authorization = %q, want marker", headers["Authorization"])
	}
	if headers["X-Trace"] != "visible" {
		t.Fatalf("X-Trace = %q, want visible", headers["X-Trace"])
	}

	payload := RedactMap(map[string]any{
		"messages":    []any{map[string]any{"content": "call Bearer sk-test-secret123456"}},
		"api_key":     "sk-test-secret123456",
		"keyMaterial": "AIzaSyASecretGeminiKeyValue1234567890",
		"nested": map[string]any{
			"token": "plain-token",
			"note":  "sk-test-secret123456",
		},
	})
	if payload["api_key"] != RedactionMarker {
		t.Fatalf("api_key was not redacted: %#v", payload["api_key"])
	}
	if payload["keyMaterial"] != RedactionMarker {
		t.Fatalf("keyMaterial was not redacted: %#v", payload["keyMaterial"])
	}
	nested := payload["nested"].(map[string]any)
	if nested["token"] != RedactionMarker {
		t.Fatalf("nested token was not redacted: %#v", nested["token"])
	}
	if strings.Contains(nested["note"].(string), "sk-test-secret") {
		t.Fatalf("secret pattern leaked in note: %#v", nested["note"])
	}
	if got := RedactString("gemini AIzaSyASecretGeminiKeyValue1234567890"); strings.Contains(got, "AIza") {
		t.Fatalf("Gemini key leaked in string: %q", got)
	}
	usage := RedactMap(map[string]any{"prompt_tokens": 2, "completion_tokens": 3, "total_tokens": 5})
	if usage["prompt_tokens"] != 2 || usage["completion_tokens"] != 3 || usage["total_tokens"] != 5 {
		t.Fatalf("usage token counters should not be redacted: %#v", usage)
	}
}
