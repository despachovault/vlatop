package desktop

import (
	"testing"
	"time"

	"github.com/despachovault/vlatop/internal/incus"
)

func TestGUIManagerLifecycle(t *testing.T) {
	m := NewGUIManager()
	d1 := m.allocateDisplay(1)
	d2 := m.allocateDisplay(1)
	if d1 != 100 || d2 != 101 {
		t.Fatalf("expected displays 100 and 101, got %d and %d", d1, d2)
	}
	m.Put(&activeGUISession{
		GUISession: incus.GUISession{ID: "ana-d100", PkgName: "libreoffice", Display: 100, Running: true},
		UserID:     1,
		LastSeen:   time.Now().Add(-15 * time.Minute),
	})
	m.Put(&activeGUISession{
		GUISession: incus.GUISession{ID: "ana-d101", PkgName: "evince", Display: 101, Running: true},
		UserID:     1,
		LastSeen:   time.Now(),
	})

	if len(m.ListForUser(2)) != 0 {
		t.Fatal("user 2 must not see user 1 GUI sessions")
	}
	expired := m.PopExpired(10 * time.Minute)
	if len(expired) != 1 || expired[0].ID != "ana-d100" {
		t.Fatalf("expected only ana-d100 to expire, got %+v", expired)
	}
	if _, ok := m.Get("ana-d101"); !ok {
		t.Fatal("expected active session ana-d101 to remain")
	}
}
