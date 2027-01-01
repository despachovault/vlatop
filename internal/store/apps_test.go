package store

import (
	"path/filepath"
	"testing"
)

func TestStoreAppSeedAndRequestFlow(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "vlatop.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	u := &User{
		Username:      "ana",
		DisplayName:   "ana",
		PasswordHash:  "hash",
		DiskGB:        10,
		MemoryMB:      1024,
		CPUs:          2,
		ContainerName: "vlatop-ana",
	}
	if err := st.CreateUser(u); err != nil {
		t.Fatalf("create user: %v", err)
	}

	apps, err := st.ListStoreApps(u.ID, false)
	if err != nil {
		t.Fatalf("list store apps: %v", err)
	}
	if len(apps) < 10 {
		t.Fatalf("expected seeded official Debian apps, got %d", len(apps))
	}

	if err := st.SetUserAppInstalled(u.ID, "htop", true); err != nil {
		t.Fatalf("mark installed: %v", err)
	}
	apps, _ = st.ListStoreApps(u.ID, false)
	found := false
	for _, a := range apps {
		if a.PkgName == "htop" && a.Installed {
			found = true
		}
	}
	if !found {
		t.Fatal("expected htop to be marked installed")
	}

	req := &AptRequest{
		UserID:  u.ID,
		AppName: "Syncthing",
		PkgHint: "syncthing",
		RepoURL: "https://apt.syncthing.net/",
		Note:    "Para sincronizar apuntes",
	}
	if err := st.CreateAptRequest(req); err != nil {
		t.Fatalf("create apt request: %v", err)
	}
	if err := st.ReviewAptRequest(req.ID, "approved", "Aprobado"); err != nil {
		t.Fatalf("review request: %v", err)
	}
	got, err := st.GetAptRequest(req.ID)
	if err != nil || got.Status != "approved" {
		t.Fatalf("expected approved request, got %+v (err=%v)", got, err)
	}

	repo := &AptRepo{
		Name:       "Syncthing",
		RepoURL:    "https://apt.syncthing.net/",
		Suite:      "syncthing",
		Components: "stable",
	}
	if err := st.CreateAptRepo(repo); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	rid := repo.ID
	if err := st.UpsertStoreApp(&StoreApp{
		PkgName:      "syncthing",
		DisplayName:  "Syncthing",
		SourceRepoID: &rid,
	}); err != nil {
		t.Fatalf("upsert app: %v", err)
	}
	if err := st.RevokeAptRepo(repo.ID); err != nil {
		t.Fatalf("revoke repo: %v", err)
	}
	app, err := st.GetStoreAppByPkg("syncthing")
	if err != nil || !app.Blocked {
		t.Fatalf("expected app to be blocked when repo is revoked, got %+v (err=%v)", app, err)
	}
}
