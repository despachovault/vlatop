package incus

import "testing"

func TestValidatePackageName(t *testing.T) {
	for _, ok := range []string{"libreoffice", "htop", "python3-venv", "p7zip-full", "g++", "firefox-esr"} {
		if err := ValidatePackageName(ok); err != nil {
			t.Fatalf("expected %q to be valid, got %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-y", "htop; rm -rf /", "htop && id", "PKG", "bad name"} {
		if err := ValidatePackageName(bad); err == nil {
			t.Fatalf("expected %q to be invalid", bad)
		}
	}
}

func TestValidateHTTPSURL(t *testing.T) {
	for _, ok := range []string{"https://deb.nodesource.com/node_22.x", "https://apt.syncthing.net/"} {
		if err := ValidateHTTPSURL(ok); err != nil {
			t.Fatalf("expected %q to be valid, got %v", ok, err)
		}
	}
	for _, bad := range []string{"", "http://insecure.example/repo", "file:///etc/passwd", "javascript:alert(1)", "not-a-url"} {
		if err := ValidateHTTPSURL(bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}
