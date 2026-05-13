package config

import (
	"strings"
	"testing"
)

func TestLoadRejectsImplicitDevelopmentEncryptionKeyInProduction(t *testing.T) {
	t.Setenv("APP_ENV", "production")

	_, err := Load()
	if err == nil {
		t.Fatal("expected production config to reject implicit development encryption key")
	}
	if !strings.Contains(err.Error(), "ENCRYPTION_KEY must not use the development sample value") {
		t.Fatalf("expected explicit encryption key error, got %v", err)
	}
}

func TestLoadRejectsExplicitDevelopmentEncryptionKeyInProduction(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("ENCRYPTION_KEY", developmentEncryptionKey)

	_, err := Load()
	if err == nil {
		t.Fatal("expected production config to reject explicit development encryption key")
	}
	if !strings.Contains(err.Error(), "ENCRYPTION_KEY must not use the development sample value") {
		t.Fatalf("expected development encryption key error, got %v", err)
	}
}

func TestLoadAllowsExplicitProductionEncryptionKey(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("ENCRYPTION_KEY", "abcdefghijklmnopqrstuvwxyz123456")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected explicit production encryption key to load: %v", err)
	}
	if cfg.Security.EncryptionKey != "abcdefghijklmnopqrstuvwxyz123456" {
		t.Fatalf("unexpected encryption key %q", cfg.Security.EncryptionKey)
	}
}
