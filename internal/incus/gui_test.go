package incus

import "testing"

func TestValidateExecCmd(t *testing.T) {
	for _, ok := range []string{"libreoffice", "evince", "geany", "firefox-esr", "vlc"} {
		if err := ValidateExecCmd(ok); err != nil {
			t.Fatalf("expected %q to be valid, got %v", ok, err)
		}
	}
	for _, bad := range []string{"", "libreoffice; id", "vlc && whoami", "../bin/sh", "FOO", "bad cmd"} {
		if err := ValidateExecCmd(bad); err == nil {
			t.Fatalf("expected %q to be invalid", bad)
		}
	}
}
