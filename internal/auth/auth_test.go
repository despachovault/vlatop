package auth

import (
	"path/filepath"
	"testing"

	"github.com/despachovault/vlatop/internal/store"
)

func TestValidateUsername(t *testing.T) {
	valid := []string{"ana", "carlos_1", "dev-02"}
	for _, u := range valid {
		if err := ValidateUsername(u); err != nil {
			t.Fatalf("expected %q to be valid, got %v", u, err)
		}
	}
	invalid := []string{"", "a", "root", "admin", "vlatop", "Ana", "../etc", "1abc", "bad name"}
	for _, u := range invalid {
		if err := ValidateUsername(u); err == nil {
			t.Fatalf("expected %q to be invalid", u)
		}
	}
}

func TestAdminTokenLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	svc := New(st, false)
	raw, rec, err := svc.CreateAdminToken("laptop")
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	if rec.TokenHash == raw {
		t.Fatal("stored token hash must not match plaintext token")
	}
	got, err := svc.VerifyAdminToken(raw)
	if err != nil || got.ID != rec.ID {
		t.Fatalf("expected valid token, got %v (err=%v)", got, err)
	}
	if _, err := svc.VerifyAdminToken(raw + "x"); err == nil {
		t.Fatal("expected tampered token to fail verification")
	}
	if err := st.RevokeAdminToken(rec.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := svc.VerifyAdminToken(raw); err != ErrTokenExpired {
		t.Fatalf("expected ErrTokenExpired after revoke, got %v", err)
	}
}
