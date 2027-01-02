package embedded

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// VPN directories and constants mirror deploy/embedded/vpn.mjs.
const (
	VPNDir             = "/config/vpn"
	routeTable         = "51820"
	killswitchChain    = "WHYDAH_VPN_KS"
	appChain           = "WHYDAH_VPN_APP"
	appPort            = "8787"
	rulePrefLoopback   = "90"
	rulePrefSubnet     = "91"
	rulePrefAppReplies = "92"
	rulePrefLocalIP    = "93"
	rulePrefUID        = 100
)

// WGConfig is parsed WireGuard config.
type WGConfig struct {
	Interface map[string]string
	Peers     []map[string]string
}

// VPN implements the embedded WireGuard + killswitch controller.
type VPN struct {
	appUID int
	appGID int
	qbtUID int
	sabUID int
	logger *log.Logger
	mu     sync.Mutex

	originalResolv   *string
	killswitchActive bool
	dnsRoutes        []string
	lastStatus       map[string]any
}

// NewVPN creates a VPN controller from environment identity values.
func NewVPN() *VPN {
	appUID := envID(os.Getenv("WHYDAH_APP_UID"), 1000)
	appGID := envID(os.Getenv("WHYDAH_APP_GID"), 1000)
	return &VPN{
		appUID: appUID, appGID: appGID, qbtUID: QBTUID, sabUID: SABUID,
		logger:     log.New(os.Stdout, "", 0),
		lastStatus: map[string]any{"state": "disconnected", "error": nil, "since": nil},
	}
}

func envID(value string, fallback int) int {
	id, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || id <= 0 || id > 65535 {
		return fallback
	}
	return id
}

func (v *VPN) logf(message string, extra map[string]any) {
	line := time.Now().UTC().Format("2006-01-02T15:04:05.000Z") + " [vpn] " + message
	if extra != nil {
		encoded, _ := json.Marshal(extra)
		line += " " + string(encoded)
	}
	v.logger.Println(line)
}

func (v *VPN) configFile() string  { return filepath.Join(VPNDir, "wg0.conf") }
func (v *VPN) enabledFile() string { return filepath.Join(VPNDir, "enabled") }
func (v *VPN) scopeFile() string   { return filepath.Join(VPNDir, "scope") }
func (v *VPN) tokenFile() string   { return filepath.Join(VPNDir, "control-token") }

func runShell(ctx context.Context, command string, args []string, uid, gid int, ignoreFailure bool, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, command, args...)
	cmd.Env = os.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ignoreFailure {
			return "", nil
		}
		message := err.Error()
		if text := strings.TrimSpace(stderr.String()); text != "" {
			message = text
		}
		return "", fmt.Errorf("%s %s: %s", command, strings.Join(args, " "), message)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (v *VPN) sh(command string, args []string, ignoreFailure bool) (string, error) {
	return runShell(context.Background(), command, args, 0, 0, ignoreFailure, 20*time.Second)
}

func (v *VPN) ruleExists(command string, args []string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	return cmd.Run() == nil
}

// EnsureDirs creates the VPN dir and control token file.
func (v *VPN) EnsureDirs() error {
	if err := os.MkdirAll(VPNDir, 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(v.tokenFile()); os.IsNotExist(err) {
		token := randomHex(24)
		if err := os.WriteFile(v.tokenFile(), []byte(token), 0o600); err != nil {
			return err
		}
		_ = os.Chmod(v.tokenFile(), 0o600)
	}
	if _, err := os.Stat(v.configFile()); err == nil {
		_ = os.Chmod(v.configFile(), 0o600)
	}
	return nil
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

// ControlToken reads the control API token.
func (v *VPN) ControlToken() string {
	data, err := os.ReadFile(v.tokenFile())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// ParseWireGuardConfig mirrors parseWireGuardConfig.
func ParseWireGuardConfig(config string) (WGConfig, error) {
	parsed := WGConfig{Interface: map[string]string{}, Peers: []map[string]string{}}
	current := "interface"
	headerPattern := regexp.MustCompile(`(?i)^\[(Interface|Peer)\]$`)
	kvPattern := regexp.MustCompile(`^([A-Za-z]+)\s*=\s*(.+)$`)
	for _, rawLine := range strings.Split(strings.ReplaceAll(config, "\r\n", "\n"), "\n") {
		line := rawLine
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if header := headerPattern.FindStringSubmatch(line); len(header) > 1 {
			current = strings.ToLower(header[1])
			if current == "peer" {
				parsed.Peers = append(parsed.Peers, map[string]string{})
			}
			continue
		}
		kv := kvPattern.FindStringSubmatch(line)
		if len(kv) < 3 {
			continue
		}
		if current == "interface" {
			parsed.Interface[strings.ToLower(kv[1])] = strings.TrimSpace(kv[2])
		} else if len(parsed.Peers) > 0 {
			parsed.Peers[len(parsed.Peers)-1][strings.ToLower(kv[1])] = strings.TrimSpace(kv[2])
		}
	}
	if parsed.Interface["privatekey"] == "" {
		return WGConfig{}, fmt.Errorf("WireGuard config is missing [Interface] PrivateKey")
	}
	if len(parsed.Peers) == 0 {
		return WGConfig{}, fmt.Errorf("WireGuard config has no [Peer] section")
	}
	return parsed, nil
}

func nativeConfig(config string) string {
	lines := []string{"[Interface]"}
	skipPattern := regexp.MustCompile(`(?i)^(Address|DNS|MTU|PostUp|PreDown|PostDown|SaveConfig)\s*=`)
	for _, rawLine := range strings.Split(strings.ReplaceAll(config, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if skipPattern.MatchString(line) {
			continue
		}
		if line != "" {
			lines = append(lines, rawLine)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func dnsServers(parsed WGConfig) []string {
	out := []string{}
	for _, entry := range strings.Split(parsed.Interface["dns"], ",") {
		if trimmed := strings.TrimSpace(entry); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

var eth0InetPattern = regexp.MustCompile(`\binet\s+(\d+\.\d+\.\d+\.\d+)/(\d+)`)

func (v *VPN) containerIPAndSubnet() (string, string) {
	out, err := v.sh("ip", []string{"-o", "-f", "inet", "addr", "show", "eth0"}, true)
	if err != nil || out == "" {
		return "", ""
	}
	match := eth0InetPattern.FindStringSubmatch(out)
	if len(match) < 3 {
		return "", ""
	}
	ip := match[1]
	prefix, _ := strconv.Atoi(match[2])
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return ip, ""
	}
	octets := make([]uint32, 4)
	for i := range parts {
		value, _ := strconv.Atoi(parts[i])
		octets[i] = uint32(value)
	}
	address := (octets[0] << 24) | (octets[1] << 16) | (octets[2] << 8) | octets[3]
	var mask uint32
	if prefix != 0 {
		mask = ^uint32(0) << (32 - prefix)
	}
	network := address & mask
	dotted := fmt.Sprintf("%d.%d.%d.%d", network>>24, (network>>16)&255, (network>>8)&255, network&255)
	return ip, fmt.Sprintf("%s/%d", dotted, prefix)
}

// NormalizeScope normalizes the VPN scope value.
func NormalizeScope(scope string) string {
	switch scope {
	case "usenet", "both", "everything":
		return scope
	default:
		return "torrent"
	}
}

// ScopedUIDs returns UIDs routed through the tunnel for a scope.
func (v *VPN) ScopedUIDs(scope string) []int {
	switch NormalizeScope(scope) {
	case "usenet":
		return []int{v.sabUID}
	case "both":
		return []int{v.qbtUID, v.sabUID}
	case "everything":
		return []int{v.appUID, v.qbtUID, v.sabUID}
	default:
		return []int{v.qbtUID}
	}
}

func (v *VPN) ensureKillswitch(uids []int, endpointIP string, endpointPort int) error {
	_, _ = v.sh("iptables", []string{"-N", killswitchChain}, true)
	_, _ = v.sh("iptables", []string{"-F", killswitchChain}, true)
	_, _ = v.sh("iptables", []string{"-N", appChain}, true)
	_, _ = v.sh("iptables", []string{"-F", appChain}, true)
	endpointRule := []string(nil)
	if endpointIP != "" && endpointPort > 0 {
		endpointRule = []string{"-d", endpointIP, "-p", "udp", "--dport", strconv.Itoa(endpointPort), "-j", "ACCEPT"}
	}
	if endpointRule != nil {
		if _, err := v.sh("iptables", append([]string{"-A", killswitchChain}, endpointRule...), false); err != nil {
			return err
		}
	}
	if _, err := v.sh("iptables", []string{"-A", killswitchChain, "-o", "lo", "-j", "ACCEPT"}, false); err != nil {
		return err
	}
	if _, err := v.sh("iptables", []string{"-A", killswitchChain, "-o", "wg0", "-j", "ACCEPT"}, false); err != nil {
		return err
	}
	if _, err := v.sh("iptables", []string{"-A", killswitchChain, "-j", "DROP"}, false); err != nil {
		return err
	}
	if _, err := v.sh("iptables", []string{"-A", appChain, "-p", "tcp", "--sport", appPort, "-j", "ACCEPT"}, false); err != nil {
		return err
	}
	if endpointRule != nil {
		if _, err := v.sh("iptables", append([]string{"-A", appChain}, endpointRule...), false); err != nil {
			return err
		}
	}
	if _, err := v.sh("iptables", []string{"-A", appChain, "-o", "lo", "-j", "ACCEPT"}, false); err != nil {
		return err
	}
	if _, err := v.sh("iptables", []string{"-A", appChain, "-o", "wg0", "-j", "ACCEPT"}, false); err != nil {
		return err
	}
	if _, err := v.sh("iptables", []string{"-A", appChain, "-j", "DROP"}, false); err != nil {
		return err
	}
	managed := []int{v.appUID, v.qbtUID, v.sabUID}
	for _, uid := range managed {
		for _, target := range []string{killswitchChain, appChain} {
			jump := []string{"-m", "owner", "--uid-owner", strconv.Itoa(uid), "-j", target}
			checkArgs := append([]string{"-C", "OUTPUT"}, jump...)
			for v.ruleExists("iptables", checkArgs) {
				deleteArgs := append([]string{"-D", "OUTPUT"}, jump...)
				_, _ = v.sh("iptables", deleteArgs, true)
			}
		}
	}
	for _, uid := range uids {
		target := killswitchChain
		if uid == v.appUID {
			target = appChain
		}
		if _, err := v.sh("iptables", []string{"-I", "OUTPUT", "1", "-m", "owner", "--uid-owner", strconv.Itoa(uid), "-j", target}, false); err != nil {
			return err
		}
	}
	for _, uid := range managed {
		drop := []string{"-m", "owner", "--uid-owner", strconv.Itoa(uid), "-j", "DROP"}
		checkArgs := append([]string{"-C", "OUTPUT"}, drop...)
		for v.ruleExists("ip6tables", checkArgs) {
			deleteArgs := append([]string{"-D", "OUTPUT"}, drop...)
			_, _ = v.sh("ip6tables", deleteArgs, true)
		}
	}
	for _, uid := range uids {
		if _, err := v.sh("ip6tables", []string{"-I", "OUTPUT", "1", "-m", "owner", "--uid-owner", strconv.Itoa(uid), "-j", "DROP"}, false); err != nil {
			return err
		}
	}
	v.mu.Lock()
	v.killswitchActive = true
	v.mu.Unlock()
	v.logf("killswitch active", map[string]any{"uids": uids})
	return nil
}

var ipv4Pattern = regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`)

func (v *VPN) setDNS(servers []string) error {
	if len(servers) == 0 {
		return nil
	}
	v.mu.Lock()
	if v.originalResolv == nil {
		data, err := os.ReadFile("/etc/resolv.conf")
		text := ""
		if err == nil {
			text = string(data)
		}
		v.originalResolv = &text
	}
	v.mu.Unlock()
	for _, server := range servers {
		if !ipv4Pattern.MatchString(server) || strings.HasPrefix(server, "127.") {
			continue
		}
		_, _ = v.sh("ip", []string{"route", "replace", server + "/32", "dev", "wg0"}, true)
		v.mu.Lock()
		found := false
		for _, existing := range v.dnsRoutes {
			if existing == server {
				found = true
				break
			}
		}
		if !found {
			v.dnsRoutes = append(v.dnsRoutes, server)
		}
		v.mu.Unlock()
	}
	lines := make([]string, 0, len(servers))
	for _, server := range servers {
		lines = append(lines, "nameserver "+server)
	}
	if err := os.WriteFile("/etc/resolv.conf", []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	return nil
}

func (v *VPN) restoreDNS() {
	v.mu.Lock()
	routes := append([]string{}, v.dnsRoutes...)
	v.dnsRoutes = nil
	original := v.originalResolv
	v.mu.Unlock()
	for _, server := range routes {
		_, _ = v.sh("ip", []string{"route", "del", server + "/32", "dev", "wg0"}, true)
	}
	if original == nil {
		return
	}
	_ = os.WriteFile("/etc/resolv.conf", []byte(*original), 0o644)
	v.mu.Lock()
	v.originalResolv = nil
	v.mu.Unlock()
}

func (v *VPN) clearRules() {
	prefs := []string{rulePrefLoopback, rulePrefSubnet, rulePrefAppReplies, rulePrefLocalIP}
	for i := 0; i < 3; i++ {
		prefs = append(prefs, strconv.Itoa(rulePrefUID+i))
	}
	for _, pref := range prefs {
		_, _ = v.sh("ip", []string{"rule", "del", "pref", pref}, true)
	}
	_, _ = v.sh("ip", []string{"route", "flush", "table", routeTable}, true)
	_, _ = v.sh("ip", []string{"link", "del", "wg0"}, true)
}

func (v *VPN) applyRouting(uids []int) error {
	localIP, subnet := v.containerIPAndSubnet()
	_, _ = v.sh("ip", []string{"rule", "add", "pref", rulePrefLoopback, "to", "127.0.0.0/8", "lookup", "main"}, true)
	if subnet != "" {
		_, _ = v.sh("ip", []string{"rule", "add", "pref", rulePrefSubnet, "to", subnet, "lookup", "main"}, true)
	}
	hasApp := false
	for _, uid := range uids {
		if uid == v.appUID {
			hasApp = true
		}
	}
	if hasApp {
		_, _ = v.sh("ip", []string{"rule", "add", "pref", rulePrefAppReplies, "ipproto", "tcp", "sport", appPort, "uidrange", fmt.Sprintf("%d-%d", v.appUID, v.appUID), "lookup", "main"}, true)
	}
	if localIP != "" {
		_, _ = v.sh("ip", []string{"rule", "add", "pref", rulePrefLocalIP, "from", localIP + "/32", "lookup", "main"}, true)
	}
	pref := rulePrefUID
	for _, uid := range uids {
		_, _ = v.sh("ip", []string{"rule", "add", "pref", strconv.Itoa(pref), "uidrange", fmt.Sprintf("%d-%d", uid, uid), "lookup", routeTable}, true)
		pref++
	}
	_, err := v.sh("ip", []string{"route", "replace", "default", "dev", "wg0", "table", routeTable}, false)
	return err
}

var endpointPattern = regexp.MustCompile(`^(\d+\.\d+\.\d+\.\d+):(\d+)$`)

func (v *VPN) tunnelEndpoint() (string, int) {
	out, _ := v.sh("wg", []string{"show", "wg0", "endpoints"}, true)
	first := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			first = line
			break
		}
	}
	if first == "" {
		return "", 0
	}
	parts := strings.Split(first, "\t")
	if len(parts) < 2 {
		return "", 0
	}
	value := strings.TrimSpace(parts[1])
	match := endpointPattern.FindStringSubmatch(value)
	if len(match) < 3 {
		return "", 0
	}
	port, _ := strconv.Atoi(match[2])
	return match[1], port
}

// Up brings the tunnel up with a WireGuard config and scope.
func (v *VPN) Up(config, scope string) (map[string]any, error) {
	normalized := NormalizeScope(scope)
	uids := v.ScopedUIDs(normalized)
	parsed, err := ParseWireGuardConfig(config)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(v.configFile(), []byte(config), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(v.enabledFile(), []byte("1"), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(v.scopeFile(), []byte(normalized), 0o600); err != nil {
		return nil, err
	}
	v.restoreDNS()
	v.clearRules()
	if err := v.ensureKillswitch(uids, "", 0); err != nil {
		return nil, err
	}
	stripped := filepath.Join(VPNDir, "wg0.setconf")
	if err := os.WriteFile(stripped, []byte(nativeConfig(config)), 0o600); err != nil {
		return nil, err
	}
	if _, err := v.sh("ip", []string{"link", "add", "wg0", "type", "wireguard"}, false); err != nil {
		return nil, err
	}
	if _, err := v.sh("wg", []string{"setconf", "wg0", stripped}, false); err != nil {
		return nil, err
	}
	endpointIP, endpointPort := v.tunnelEndpoint()
	if err := v.ensureKillswitch(uids, endpointIP, endpointPort); err != nil {
		return nil, err
	}
	addresses := []string{}
	for _, entry := range strings.Split(parsed.Interface["address"], ",") {
		trimmed := strings.TrimSpace(entry)
		if trimmed != "" && !strings.Contains(trimmed, ":") {
			addresses = append(addresses, trimmed)
		}
	}
	for _, address := range addresses {
		if _, err := v.sh("ip", []string{"addr", "add", address, "dev", "wg0"}, false); err != nil {
			return nil, err
		}
	}
	if parsed.Interface["mtu"] != "" {
		if _, err := v.sh("ip", []string{"link", "set", "mtu", parsed.Interface["mtu"], "dev", "wg0"}, false); err != nil {
			return nil, err
		}
	}
	if _, err := v.sh("ip", []string{"link", "set", "up", "dev", "wg0"}, false); err != nil {
		return nil, err
	}
	if err := v.applyRouting(uids); err != nil {
		return nil, err
	}
	if err := v.setDNS(dnsServers(parsed)); err != nil {
		return nil, err
	}
	v.mu.Lock()
	v.lastStatus = map[string]any{"state": "connected", "error": nil, "since": time.Now().UnixMilli()}
	v.mu.Unlock()
	var address any
	if len(addresses) > 0 {
		address = addresses[0]
	}
	peer := any(nil)
	if len(parsed.Peers) > 0 {
		if endpoint, ok := parsed.Peers[0]["endpoint"]; ok {
			peer = endpoint
		}
	}
	v.logf("tunnel up", map[string]any{"address": address, "peer": peer, "scope": normalized, "uids": uids})
	return v.Status(), nil
}

// Down tears the tunnel down and restores DNS/firewall state.
func (v *VPN) Down() map[string]any {
	_ = os.WriteFile(v.enabledFile(), []byte("0"), 0o600)
	v.clearRules()
	v.restoreDNS()
	v.mu.Lock()
	v.lastStatus = map[string]any{"state": "disconnected", "error": nil, "since": time.Now().UnixMilli()}
	v.mu.Unlock()
	v.logf("tunnel down", nil)
	return v.Status()
}

// CurrentScope returns the persisted scope.
func (v *VPN) CurrentScope() string {
	data, err := os.ReadFile(v.scopeFile())
	if err != nil {
		return "torrent"
	}
	return NormalizeScope(strings.TrimSpace(string(data)))
}

// Status returns wg status.
func (v *VPN) Status() map[string]any {
	out, _ := v.sh("wg", []string{"show", "wg0", "dump"}, true)
	if out == "" {
		v.mu.Lock()
		active := v.killswitchActive
		v.mu.Unlock()
		return map[string]any{"state": "disconnected", "killswitch": active, "scope": v.CurrentScope(), "interface": nil, "peer": nil, "lastHandshake": nil}
	}
	lines := strings.Split(out, "\n")
	parts := []string{}
	for _, line := range lines {
		if len(strings.Split(line, "\t")) >= 8 {
			parts = strings.Split(line, "\t")
			break
		}
	}
	handshake := 0
	if len(parts) > 4 {
		handshake, _ = strconv.Atoi(parts[4])
	}
	var endpoint any
	if len(parts) > 2 {
		endpoint = parts[2]
	}
	if endpoint == "" {
		endpoint = nil
	}
	var lastHandshake any
	var handshakeAge any
	if handshake > 0 {
		lastHandshake = int64(handshake) * 1000
		handshakeAge = int64(time.Now().Unix() - int64(handshake))
	}
	rx, tx := int64(0), int64(0)
	if len(parts) > 5 {
		rx, _ = strconv.ParseInt(parts[5], 10, 64)
	}
	if len(parts) > 6 {
		tx, _ = strconv.ParseInt(parts[6], 10, 64)
	}
	v.mu.Lock()
	active := v.killswitchActive
	v.mu.Unlock()
	return map[string]any{
		"state": "connected", "killswitch": active, "scope": v.CurrentScope(), "interface": "wg0",
		"endpoint": endpoint, "lastHandshake": lastHandshake, "handshakeAgeSec": handshakeAge, "rxBytes": rx, "txBytes": tx,
	}
}

// PublicIP fetches the exit IP from within the torrent UID.
func (v *VPN) PublicIP() *string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := buildCommand(exe, []string{"__fetch-ip"}, os.Environ(), v.qbtUID, v.appGID)
	cmd = exec.CommandContext(ctx, exe, "__fetch-ip")
	cmd.Env = os.Environ()
	if attr := processCredentials(v.qbtUID, v.appGID); attr != nil {
		setSysProcAttr(cmd, attr)
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil
	}
	ip := strings.TrimSpace(stdout.String())
	if !ipv4Pattern.MatchString(ip) {
		return nil
	}
	return &ip
}

// Initialize arms the killswitch and restores a saved tunnel.
func (v *VPN) Initialize() {
	_ = v.EnsureDirs()
	scope := v.CurrentScope()
	_, configErr := os.Stat(v.configFile())
	configured := configErr == nil
	if configured {
		_ = v.ensureKillswitch(v.ScopedUIDs(scope), "", 0)
	}
	enabledData, enabledErr := os.ReadFile(v.enabledFile())
	enabled := enabledErr == nil && strings.TrimSpace(string(enabledData)) == "1"
	if enabled && configured {
		configData, err := os.ReadFile(v.configFile())
		if err == nil {
			if _, err := v.Up(string(configData), scope); err != nil {
				v.logf("could not restore tunnel", map[string]any{"error": err.Error()})
				v.mu.Lock()
				v.lastStatus = map[string]any{"state": "error", "error": err.Error(), "since": time.Now().UnixMilli()}
				v.mu.Unlock()
			} else {
				v.logf("restored tunnel from last config", map[string]any{"scope": scope})
			}
		}
	}
}

func (v *VPN) azirePortForward(token, internalIPv4 string) (map[string]any, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "__azire-portforward")
	env := append(os.Environ(), "AZIRE_TOKEN="+token, "AZIRE_IPV4="+internalIPv4)
	cmd.Env = env
	if attr := processCredentials(v.qbtUID, v.appGID); attr != nil {
		setSysProcAttr(cmd, attr)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("azire helper failed: %s", strings.TrimSpace(stderr.String()))
	}
	var result struct {
		Status int            `json:"status"`
		JSON   map[string]any `json:"json"`
		Text   string         `json:"text"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		return nil, fmt.Errorf("Azire port-forward helper returned invalid output")
	}
	data, _ := result.JSON["data"].(map[string]any)
	port, hasPort := data["port"]
	portNumber, _ := port.(float64)
	if result.Status < 200 || result.Status >= 300 || !hasPort || portNumber == 0 {
		message, _ := result.JSON["message"].(string)
		if message == "" {
			message = result.Text
		}
		if message == "" {
			message = "unknown error"
		}
		return nil, fmt.Errorf("Azire port forwarding failed (%d): %s", result.Status, message)
	}
	expiresAt, _ := data["expires_at"].(float64)
	internal, _ := data["internal_ipv4"].(string)
	return map[string]any{"port": int(portNumber), "expiresAt": int64(expiresAt * 1000), "internalIpv4": internal}, nil
}

// StartControlServer starts the loopback control API.
func (v *VPN) StartControlServer() error {
	token := v.ControlToken()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(code int, body any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(body)
		}
		if r.Header.Get("x-whydah-vpn-token") != token {
			send(403, map[string]any{"error": "forbidden"})
			return
		}
		readBody := func() (map[string]any, error) {
			data, err := io.ReadAll(io.LimitReader(r.Body, 256_001))
			if err != nil {
				return nil, err
			}
			if len(data) > 256_000 {
				return nil, fmt.Errorf("payload too large")
			}
			body := map[string]any{}
			if len(data) > 0 {
				if err := json.Unmarshal(data, &body); err != nil {
					return nil, err
				}
			}
			return body, nil
		}
		fail := func(err error) {
			v.mu.Lock()
			v.lastStatus = map[string]any{"state": "error", "error": err.Error(), "since": time.Now().UnixMilli()}
			v.mu.Unlock()
			send(500, map[string]any{"error": err.Error()})
		}
		path := r.URL.Path
		switch {
		case r.Method == "GET" && path == "/v1/status":
			status := v.Status()
			status["exitIp"] = v.PublicIP()
			send(200, status)
		case r.Method == "GET" && path == "/v1/publicip":
			send(200, map[string]any{"ip": v.PublicIP()})
		case r.Method == "POST" && (path == "/v1/up" || path == "/v1/config"):
			body, err := readBody()
			if err != nil {
				fail(err)
				return
			}
			config, _ := body["config"].(string)
			if config == "" {
				send(400, map[string]any{"error": "config required"})
				return
			}
			scope, _ := body["scope"].(string)
			result, err := v.Up(config, scope)
			if err != nil {
				fail(err)
				return
			}
			result["exitIp"] = v.PublicIP()
			send(200, result)
		case r.Method == "POST" && path == "/v1/down":
			send(200, v.Down())
		case r.Method == "POST" && path == "/v1/azire/portforward":
			body, err := readBody()
			if err != nil {
				fail(err)
				return
			}
			tokenValue, _ := body["token"].(string)
			ipv4, _ := body["internalIpv4"].(string)
			if tokenValue == "" || ipv4 == "" {
				send(400, map[string]any{"error": "token and internalIpv4 required"})
				return
			}
			result, err := v.azirePortForward(tokenValue, ipv4)
			if err != nil {
				fail(err)
				return
			}
			send(200, result)
		default:
			send(404, map[string]any{"error": "not found"})
		}
	})
	listener, err := net.Listen("tcp", "127.0.0.1:8099")
	if err != nil {
		return err
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	v.logf("control API listening on 127.0.0.1:8099", nil)
	return nil
}

// FetchIP is the hidden child helper that fetches the exit IP through the tunnel.
func FetchIP() error {
	client := &http.Client{Timeout: 7 * time.Second}
	response, err := client.Get("https://api.ipify.org")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	_, _ = os.Stdout.Write(data)
	return nil
}

// AzirePortForwardHelper is the hidden child helper that calls AzireVPN API.
func AzirePortForwardHelper() error {
	token := os.Getenv("AZIRE_TOKEN")
	ipv4 := os.Getenv("AZIRE_IPV4")
	payload, _ := json.Marshal(map[string]any{"internal_ipv4": ipv4})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.azirevpn.com/v3/portforwardings", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("authorization", "Bearer "+token)
	req.Header.Set("content-type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	text := string(body)
	var parsed any
	if err := json.Unmarshal(body, &parsed); err != nil {
		parsed = nil
	}
	result := map[string]any{"status": response.StatusCode, "json": parsed, "text": text}
	if len(text) > 500 {
		result["text"] = text[:500]
	}
	encoded, _ := json.Marshal(result)
	_, _ = os.Stdout.Write(encoded)
	return nil
}
