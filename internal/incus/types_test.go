package incus

import "testing"

func TestCleanRelPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{"/", "", true},
		{"Notas/a.txt", "Notas/a.txt", true},
		{"/Documentos/report.md", "Documentos/report.md", true},
		{"a/b/../c.txt", "a/c.txt", true},
		{"../../etc/passwd", "etc/passwd", true}, // jailed inside /home/<user> by Clean("/"+rel)
	}
	for _, tc := range cases {
		got, err := CleanRelPath(tc.in)
		if (err == nil) != tc.ok {
			t.Fatalf("CleanRelPath(%q) err=%v, want ok=%v", tc.in, err, tc.ok)
		}
		if got != tc.want {
			t.Fatalf("CleanRelPath(%q)=%q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsStableCandidate(t *testing.T) {
	for _, ok := range []string{"bookworm", "trixie", "bullseye"} {
		if !IsStableCandidate(ok) {
			t.Fatalf("expected %q to be stable candidate", ok)
		}
	}
	for _, bad := range []string{"sid", "unstable", "testing", "beta", "rc", "bad-1"} {
		if IsStableCandidate(bad) {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}
