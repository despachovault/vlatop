package incus

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strings"
)

// blockedPrivateCIDRs defines non-Internet address ranges blocked on egress from user containers
// so they cannot reach the host LAN, other private subnets, link-local services, or multicast.
var blockedPrivateCIDRs = []string{
	"0.0.0.0/8",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"224.0.0.0/4",
	"240.0.0.0/4",
}

// xpraProxyPortRange covers exact Xpra display ports allocated by LaunchGUIApp (displays 100..999).
const xpraProxyPortRange = "14500-15399"

// GatewayIPFromCIDR extracts the host gateway IPv4 address from a CIDR prefix such as "10.214.0.1/24".
func GatewayIPFromCIDR(subnet string) (string, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(subnet))
	if err != nil {
		return "", fmt.Errorf("subred de aislamiento inválida %q: %w", subnet, err)
	}
	if !prefix.Addr().Is4() {
		return "", fmt.Errorf("se requiere una subred IPv4 para el aislamiento: %q", subnet)
	}
	return prefix.Addr().String(), nil
}

// validateDNSServers validates a comma-separated list of IPv4 DNS server addresses
// to prevent raw.dnsmasq configuration injection.
func validateDNSServers(raw string) (string, error) {
	parts := strings.Split(raw, ",")
	var clean []string
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil || !addr.Is4() {
			return "", fmt.Errorf("servidor DNS IPv4 inválido %q", s)
		}
		clean = append(clean, addr.String())
	}
	if len(clean) == 0 {
		return "", fmt.Errorf("se requiere al menos un servidor DNS IPv4")
	}
	return strings.Join(clean, ","), nil
}

type aclRuleSpec struct {
	Direction       string
	Action          string
	Source          string
	Destination     string
	Protocol        string
	DestinationPort string
	Description     string
}

func desiredACLRules(gwIP string) []aclRuleSpec {
	rules := make([]aclRuleSpec, 0, len(blockedPrivateCIDRs)+1)
	for _, cidr := range blockedPrivateCIDRs {
		rules = append(rules, aclRuleSpec{
			Direction:   "egress",
			Action:      "drop",
			Destination: cidr,
			Description: "vlatop-block-private-" + cidr,
		})
	}
	rules = append(rules, aclRuleSpec{
		Direction:       "ingress",
		Action:          "allow",
		Source:          gwIP + "/32",
		Protocol:        "tcp",
		DestinationPort: xpraProxyPortRange,
		Description:     "vlatop-allow-xpra-proxy",
	})
	return rules
}

type incusACLJSON struct {
	Egress  []incusACLRuleJSON `json:"egress"`
	Ingress []incusACLRuleJSON `json:"ingress"`
}

type incusACLRuleJSON struct {
	Action          string `json:"action"`
	Source          string `json:"source"`
	Destination     string `json:"destination"`
	Protocol        string `json:"protocol"`
	DestinationPort string `json:"destination_port"`
	Description     string `json:"description"`
}

func ruleMatches(existing incusACLRuleJSON, want aclRuleSpec) bool {
	return strings.EqualFold(existing.Action, want.Action) &&
		strings.TrimSpace(existing.Source) == want.Source &&
		strings.TrimSpace(existing.Destination) == want.Destination &&
		strings.EqualFold(existing.Protocol, want.Protocol) &&
		strings.TrimSpace(existing.DestinationPort) == want.DestinationPort
}

func missingACLRules(rawJSON []byte, desired []aclRuleSpec) ([]aclRuleSpec, error) {
	var acl incusACLJSON
	if err := json.Unmarshal(rawJSON, &acl); err != nil {
		return nil, fmt.Errorf("parsear ACL JSON de Incus: %w", err)
	}
	var missing []aclRuleSpec
	for _, want := range desired {
		list := acl.Egress
		if want.Direction == "ingress" {
			list = acl.Ingress
		}
		found := false
		for _, ex := range list {
			if ruleMatches(ex, want) {
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, want)
		}
	}
	return missing, nil
}

func (b *RealBackend) checkFirewallBackend(ctx context.Context) error {
	out, err := b.run(ctx, "info")
	if err != nil {
		return fmt.Errorf("comprobar firewall de Incus: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "firewall:") {
			driver := strings.TrimSpace(strings.TrimPrefix(lower, "firewall:"))
			if driver != "" && driver != "nftables" {
				return fmt.Errorf("las ACLs de red sobre bridge requieren Incus con firewall=nftables (detectado: %q)", driver)
			}
			return nil
		}
	}
	return nil
}

// EnsureNetwork creates/updates the dedicated isolated Incus bridge and ACL so containers can
// reach the public Internet only, while blocking container-to-container and LAN traffic.
func (b *RealBackend) EnsureNetwork(ctx context.Context) error {
	if !b.cfg.IsolationEnabled() {
		return nil
	}
	b.mu.Lock()
	if b.networkReady {
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()

	netName := strings.TrimSpace(b.cfg.NetworkName)
	aclName := strings.TrimSpace(b.cfg.NetworkACL)
	subnet := strings.TrimSpace(b.cfg.NetworkSubnet)
	dnsRaw := strings.TrimSpace(b.cfg.NetworkDNS)
	if netName == "" {
		netName = "vlatopbr0"
	}
	if aclName == "" {
		aclName = "vlatop-isolated"
	}
	if subnet == "" {
		subnet = "10.214.0.1/24"
	}
	if dnsRaw == "" {
		dnsRaw = "1.1.1.1,9.9.9.9"
	}

	gwIP, err := GatewayIPFromCIDR(subnet)
	if err != nil {
		return err
	}
	dnsServers, err := validateDNSServers(dnsRaw)
	if err != nil {
		return err
	}
	if err := b.checkFirewallBackend(ctx); err != nil {
		return err
	}
	if err := b.ensureIsolationACL(ctx, aclName, gwIP); err != nil {
		return err
	}

	dnsOption := "dhcp-option=option:dns-server," + dnsServers
	bridgeArgs := []string{
		"ipv4.address=" + subnet,
		"ipv4.nat=true",
		"ipv4.dhcp=true",
		"ipv6.address=none",
		"dns.mode=none",
		"raw.dnsmasq=" + dnsOption,
		"security.acls=" + aclName,
		"security.acls.default.egress.action=allow",
		"security.acls.default.ingress.action=drop",
	}

	if _, err := b.run(ctx, "network", "show", netName); err != nil {
		args := append([]string{"network", "create", netName}, bridgeArgs...)
		if _, err := b.run(ctx, args...); err != nil {
			return fmt.Errorf("crear red aislada %q: %w", netName, err)
		}
	} else {
		for _, kv := range bridgeArgs {
			key, val, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			if _, err := b.run(ctx, "network", "set", netName, key, val); err != nil {
				return fmt.Errorf("configurar red aislada %q (%s): %w", netName, key, err)
			}
		}
	}

	b.mu.Lock()
	b.networkReady = true
	b.mu.Unlock()
	return nil
}

func (b *RealBackend) ensureIsolationACL(ctx context.Context, aclName, gwIP string) error {
	raw, err := b.run(ctx, "network", "acl", "show", aclName, "--format", "json")
	if err != nil {
		if _, createErr := b.run(ctx, "network", "acl", "create", aclName,
			"description=vlatop: solo Internet, sin LAN ni vecinos",
		); createErr != nil {
			return fmt.Errorf("crear ACL %q: %w", aclName, createErr)
		}
		raw, err = b.run(ctx, "network", "acl", "show", aclName, "--format", "json")
		if err != nil {
			return fmt.Errorf("leer ACL %q tras crearla: %w", aclName, err)
		}
	}

	missing, err := missingACLRules(raw, desiredACLRules(gwIP))
	if err != nil {
		return err
	}

	// Fail closed: propagate any rule creation error instead of leaving an empty allow-egress ACL.
	for _, r := range missing {
		args := []string{"network", "acl", "rule", "add", aclName, r.Direction, "action=" + r.Action}
		if r.Source != "" {
			args = append(args, "source="+r.Source)
		}
		if r.Destination != "" {
			args = append(args, "destination="+r.Destination)
		}
		if r.Protocol != "" {
			args = append(args, "protocol="+r.Protocol)
		}
		if r.DestinationPort != "" {
			args = append(args, "destination-port="+r.DestinationPort)
		}
		if r.Description != "" {
			args = append(args, "description="+r.Description)
		}
		if _, err := b.run(ctx, args...); err != nil {
			return fmt.Errorf("añadir regla ACL %q (%s): %w", aclName, r.Description, err)
		}
	}
	return nil
}

// applyContainerIsolation attaches the container to the isolated bridge with kernel-level L2 port
// isolation (preventing container-to-container ARP/traffic) and MAC filtering.
func (b *RealBackend) applyContainerIsolation(ctx context.Context, name string) error {
	if !b.cfg.IsolationEnabled() {
		return nil
	}
	netName := strings.TrimSpace(b.cfg.NetworkName)
	if netName == "" {
		netName = "vlatopbr0"
	}

	// Disable /dev/incus inside user containers.
	if _, err := b.run(ctx, "config", "set", name, "security.guestapi", "false"); err != nil {
		return fmt.Errorf("desactivar guestapi en %q: %w", name, err)
	}

	nicArgs := []string{
		"network=" + netName,
		"security.port_isolation=true",
		"security.mac_filtering=true",
	}

	if _, err := b.run(ctx, append([]string{"config", "device", "override", name, "eth0"}, nicArgs...)...); err == nil {
		return nil
	}
	if _, err := b.run(ctx, append([]string{"config", "device", "set", name, "eth0"}, nicArgs...)...); err == nil {
		return nil
	}
	if _, err := b.run(ctx, append([]string{"config", "device", "add", name, "eth0", "nic"}, nicArgs...)...); err != nil {
		return fmt.Errorf("aplicar aislamiento de red en %q: %w", name, err)
	}
	return nil
}

// configureContainerProxy configures standard HTTP/HTTPS proxy variables inside the container
// so IPv4-only containers can reach IPv6-only Internet destinations through the host translator.
func (b *RealBackend) configureContainerProxy(ctx context.Context, name string) error {
	if !b.cfg.IsolationEnabled() || !b.cfg.IPv6TranslatorEnabled() {
		return nil
	}
	subnet := strings.TrimSpace(b.cfg.NetworkSubnet)
	if subnet == "" {
		subnet = "10.214.0.1/24"
	}
	gwIP, err := GatewayIPFromCIDR(subnet)
	if err != nil {
		return err
	}
	port := b.cfg.IPv6TranslatorPort
	if port <= 0 {
		port = 3128
	}
	proxyURL := fmt.Sprintf("http://%s:%d", gwIP, port)
	envContent := fmt.Sprintf(
		"export HTTP_PROXY=%s\nexport HTTPS_PROXY=%s\nexport http_proxy=%s\nexport https_proxy=%s\nexport NO_PROXY=localhost,127.0.0.1\nexport no_proxy=localhost,127.0.0.1\n",
		proxyURL, proxyURL, proxyURL, proxyURL,
	)
	aptContent := fmt.Sprintf(
		"Acquire::http::Proxy \"%s\";\nAcquire::https::Proxy \"%s\";\n",
		proxyURL, proxyURL,
	)
	_, _ = b.run(ctx, "exec", name, "--", "sh", "-c",
		fmt.Sprintf("printf '%%s' %q > /etc/profile.d/vlatop-proxy.sh && chmod 0644 /etc/profile.d/vlatop-proxy.sh", envContent))
	_, _ = b.run(ctx, "exec", name, "--", "sh", "-c",
		fmt.Sprintf("mkdir -p /etc/apt/apt.conf.d && printf '%%s' %q > /etc/apt/apt.conf.d/99vlatop-proxy && chmod 0644 /etc/apt/apt.conf.d/99vlatop-proxy", aptContent))
	return nil
}
