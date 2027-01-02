package embedded

import "testing"

func TestResolveIdentity(t *testing.T) {
	identity, err := ResolveIdentity(map[string]string{})
	if err != nil || identity.AppUID != 1000 || identity.AppGID != 1000 || identity.QbtUID != 59991 || identity.SabUID != 59992 {
		t.Fatalf("default = %+v err=%v", identity, err)
	}
	if _, err := ResolveIdentity(map[string]string{"PUID": "59991"}); err == nil {
		t.Fatal("expected collision error")
	}
	if _, err := ResolveIdentity(map[string]string{"PGID": "abc"}); err == nil {
		t.Fatal("expected numeric error")
	}
	if _, err := ResolveIdentity(map[string]string{"PUID": "0"}); err == nil {
		t.Fatal("expected range error")
	}
}

func TestParseWireGuardConfigAndScope(t *testing.T) {
	config := `[Interface]
PrivateKey = abc
Address = 10.0.0.2/32, fd00::2/128
DNS = 1.1.1.1, 8.8.8.8
MTU = 1380

[Peer]
PublicKey = def
Endpoint = 1.2.3.4:51820
AllowedIPs = 0.0.0.0/0
`
	parsed, err := ParseWireGuardConfig(config)
	if err != nil || parsed.Interface["privatekey"] != "abc" || parsed.Interface["address"] != "10.0.0.2/32, fd00::2/128" ||
		len(parsed.Peers) != 1 || parsed.Peers[0]["endpoint"] != "1.2.3.4:51820" {
		t.Fatalf("parsed = %+v err=%v", parsed, err)
	}
	if _, err := ParseWireGuardConfig("[Peer]\nPublicKey = x\n"); err == nil {
		t.Fatal("expected missing privatekey error")
	}
	if _, err := ParseWireGuardConfig("[Interface]\nPrivateKey = x\n"); err == nil {
		t.Fatal("expected missing peer error")
	}
	stripped := nativeConfig(config)
	if containsLine(stripped, "Address") || containsLine(stripped, "DNS") || containsLine(stripped, "MTU") || !containsLine(stripped, "Endpoint = 1.2.3.4:51820") {
		t.Fatalf("native config = %q", stripped)
	}
	vpn := &VPN{appUID: 1000, qbtUID: QBTUID, sabUID: SABUID}
	if uids := vpn.ScopedUIDs("torrent"); len(uids) != 1 || uids[0] != QBTUID {
		t.Fatalf("torrent scope = %v", uids)
	}
	if uids := vpn.ScopedUIDs("usenet"); len(uids) != 1 || uids[0] != SABUID {
		t.Fatalf("usenet scope = %v", uids)
	}
	if uids := vpn.ScopedUIDs("both"); len(uids) != 2 || uids[0] != QBTUID || uids[1] != SABUID {
		t.Fatalf("both scope = %v", uids)
	}
	if uids := vpn.ScopedUIDs("everything"); len(uids) != 3 || uids[0] != 1000 {
		t.Fatalf("everything scope = %v", uids)
	}
	if NormalizeScope("bogus") != "torrent" {
		t.Fatal("normalize scope")
	}
	if got := dnsServers(parsed); len(got) != 2 || got[0] != "1.1.1.1" || got[1] != "8.8.8.8" {
		t.Fatalf("dns = %v", got)
	}
}

func containsLine(text, needle string) bool {
	for _, line := range splitLines(text) {
		if len(line) >= len(needle) && line[:len(needle)] == needle {
			return true
		}
	}
	return false
}

func splitLines(text string) []string {
	lines := []string{}
	current := ""
	for _, char := range text {
		if char == '\n' {
			lines = append(lines, current)
			current = ""
		} else {
			current += string(char)
		}
	}
	lines = append(lines, current)
	return lines
}
