package auth

import (
	"strings"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	ok, err := VerifyPassword(hash, "correct horse battery")
	if err != nil || !ok {
		t.Fatalf("VerifyPassword(correct) = %v, %v", ok, err)
	}
	ok, err = VerifyPassword(hash, "wrong password")
	if err != nil {
		t.Fatalf("VerifyPassword(wrong): %v", err)
	}
	if ok {
		t.Fatal("wrong password accepted")
	}
}

func TestVerifyPasswordRejectsMalformedHash(t *testing.T) {
	if _, err := VerifyPassword("not-a-hash", "whatever"); err == nil {
		t.Fatal("expected error for malformed hash")
	}
}

func TestPasswordPolicy(t *testing.T) {
	if err := ValidatePassword("short"); err == nil {
		t.Fatal("expected short password to be rejected")
	}
	if err := ValidatePassword("1234567"); err == nil {
		t.Fatal("7 characters must be rejected")
	}
	if err := ValidatePassword("12345678"); err != nil {
		t.Fatalf("8 characters must be accepted: %v", err)
	}
	if err := ValidatePassword("密码密码密码密码"); err != nil {
		t.Fatalf("8 CJK characters must be accepted: %v", err)
	}
}

func TestUsernamePolicy(t *testing.T) {
	for _, name := range []string{"admin", "ops_1", "a.b-c"} {
		if err := ValidateUsername(name); err != nil {
			t.Fatalf("username %q rejected: %v", name, err)
		}
	}
	for _, name := range []string{"ab", "-admin", "admin space", ""} {
		if err := ValidateUsername(name); err == nil {
			t.Fatalf("username %q should be rejected", name)
		}
	}
}
