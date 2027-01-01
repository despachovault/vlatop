package incus

import (
	"context"
	"strings"
	"testing"

	"github.com/despachovault/vlatop/internal/config"
)

func TestGatewayIPFromCIDR(t *testing.T) {
	got, err := GatewayIPFromCIDR("10.214.0.1/24")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "10.214.0.1" {
		t.Fatalf("got %q, want %q", got, "10.214.0.1")
	}

	for _, bad := range []string{"", "not-a-cidr", "fd00::1/64"} {
		if _, err := GatewayIPFromCIDR(bad); err == nil {
			t.Fatalf("expected error for %q, got nil", bad)
		}
	}
}

func TestValidateDNSServers(t *testing.T) {
	got, err := validateDNSServers(" 1.1.1.1 , 9.9.9.9 ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "1.1.1.1,9.9.9.9" {
		t.Fatalf("got %q, want %q", got, "1.1.1.1,9.9.9.9")
	}

	for _, bad := range []string{
		"",
		"1.1.1.1\nlog-queries",
		"not-an-ip",
		"2606:4700:4700::1111",
		"1.1.1.1;rm -rf /",
	} {
		if _, err := validateDNSServers(bad); err == nil {
			t.Fatalf("expected error for %q, got nil", bad)
		}
	}
}

func TestBlockedPrivateCIDRs(t *testing.T) {
	want := map[string]bool{
		"0.0.0.0/8":      true,
		"10.0.0.0/8":     true,
		"100.64.0.0/10":  true,
		"169.254.0.0/16": true,
		"172.16.0.0/12":  true,
		"192.168.0.0/16": true,
		"224.0.0.0/4":    true,
		"240.0.0.0/4":    true,
	}
	for _, cidr := range blockedPrivateCIDRs {
		delete(want, cidr)
	}
	if len(want) > 0 {
		t.Fatalf("missing blocked private CIDRs: %v", want)
	}
	if xpraProxyPortRange != "14500-15399" {
		t.Fatalf("unexpected xpraProxyPortRange: %q", xpraProxyPortRange)
	}
}

func TestMissingACLRulesIdempotent(t *testing.T) {
	raw := []byte(`{
		"egress": [
			{"action": "drop", "destination": "10.0.0.0/8"}
		],
		"ingress": [
			{"action": "allow", "source": "10.214.0.1/32", "protocol": "tcp", "destination_port": "14500-15399"}
		]
	}`)
	desired := desiredACLRules("10.214.0.1")
	missing, err := missingACLRules(raw, desired)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Out of 9 desired rules (8 egress + 1 ingress), 2 already exist.
	if len(missing) != len(desired)-2 {
		t.Fatalf("got %d missing rules, want %d", len(missing), len(desired)-2)
	}
	for _, r := range missing {
		if r.Direction == "egress" && r.Destination == "10.0.0.0/8" {
			t.Fatalf("did not expect 10.0.0.0/8 to be missing")
		}
		if r.Direction == "ingress" && r.Source == "10.214.0.1/32" {
			t.Fatalf("did not expect ingress xpra rule to be missing")
		}
	}
}

func TestEnsureNetworkDisabledSkipsIncus(t *testing.T) {
	disabled := false
	b := NewReal(config.IncusConfig{
		Binary:         "definitely-missing-incus-binary",
		NetworkIsolate: &disabled,
	})
	if err := b.EnsureNetwork(context.Background()); err != nil {
		t.Fatalf("expected nil when isolation disabled, got %v", err)
	}
	if err := b.applyContainerIsolation(context.Background(), "vlatop-test"); err != nil {
		t.Fatalf("expected nil when isolation disabled, got %v", err)
	}
}

func TestIsolationConfigDefaults(t *testing.T) {
	cfg := config.Default()
	if !cfg.Incus.IsolationEnabled() {
		t.Fatalf("expected network isolation enabled by default")
	}
	if !cfg.Incus.IPv6TranslatorEnabled() {
		t.Fatalf("expected IPv6 translator enabled by default")
	}
	if cfg.Incus.IPv6TranslatorPort != 3128 {
		t.Fatalf("unexpected default IPv6 translator port: %d", cfg.Incus.IPv6TranslatorPort)
	}
	if cfg.Incus.NetworkName != "vlatopbr0" {
		t.Fatalf("unexpected default network name: %q", cfg.Incus.NetworkName)
	}
	if cfg.Incus.NetworkACL != "vlatop-isolated" {
		t.Fatalf("unexpected default network ACL: %q", cfg.Incus.NetworkACL)
	}
	if !strings.Contains(cfg.Incus.NetworkDNS, "1.1.1.1") {
		t.Fatalf("expected public DNS default, got %q", cfg.Incus.NetworkDNS)
	}
}
