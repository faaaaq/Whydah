package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/testutil"
)

func testLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func testSecrets(t *testing.T) *secretbox.Box {
	t.Helper()
	box, err := secretbox.FromEnvOrFile(t.TempDir(), "")
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	return box
}

func writeJSONTest(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	w.Header().Set("content-type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func TestConfigFileProviderSidecar(t *testing.T) {
	var connected bool
	var lastConnectBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "sidecar-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/conf":
			writeJSONTest(t, w, map[string]any{"configs": []any{
				map[string]any{"name": "Home", "type": "wireguard"},
				map[string]any{"name": "Work", "type": "openvpn"},
			}})
		case "/v1/vpn/connection":
			if r.Method == http.MethodPost {
				connected = true
				_ = json.NewDecoder(r.Body).Decode(&lastConnectBody)
				w.WriteHeader(http.StatusOK)
				return
			}
			if r.Method == http.MethodDelete {
				connected = false
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "/v1/vpn/status":
			state := "stopped"
			if connected {
				state = "running"
			}
			writeJSONTest(t, w, map[string]any{"status": state})
		case "/v1/publicip/ip":
			writeJSONTest(t, w, map[string]any{"public_ip": "198.51.100.7"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	wireguard := NewConfigFileProvider("wireguard", "", server.URL, "sidecar-key")
	if wireguard.ID() != "wireguard" || wireguard.Protocol() != "wireguard" || wireguard.Label() != "WireGuard (custom)" {
		t.Fatalf("wireguard provider metadata = %s %s %s", wireguard.ID(), wireguard.Protocol(), wireguard.Label())
	}
	servers, err := wireguard.ListServers(context.Background())
	if err != nil || len(servers) != 1 || servers[0].ID != "Home" || servers[0].Name != "Home" || servers[0].Hostname != "Home" {
		t.Fatalf("wireguard servers = %+v err=%v", servers, err)
	}
	openvpn := NewConfigFileProvider("openvpn", "", server.URL, "sidecar-key")
	servers, err = openvpn.ListServers(context.Background())
	if err != nil || len(servers) != 1 || servers[0].ID != "Work" || openvpn.Label() != "OpenVPN (custom)" {
		t.Fatalf("openvpn servers = %+v err=%v", servers, err)
	}

	status, err := wireguard.Status(context.Background())
	if err != nil || status.State != StateDisconnected {
		t.Fatalf("initial status = %+v err=%v", status, err)
	}
	if err := wireguard.Connect(context.Background(), servers[0]); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if lastConnectBody["vpn"] != "wireguard" || lastConnectBody["config"] != "Work" {
		t.Fatalf("connect body = %v", lastConnectBody)
	}
	status, _ = wireguard.Status(context.Background())
	if status.State != StateConnected {
		t.Fatalf("connected status = %+v", status)
	}
	ip, err := wireguard.PublicIP(context.Background())
	if err != nil || ip != "198.51.100.7" {
		t.Fatalf("public ip = %q err=%v", ip, err)
	}
	if err := wireguard.Disconnect(context.Background()); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	status, _ = wireguard.Status(context.Background())
	if status.State != StateDisconnected {
		t.Fatalf("disconnected status = %+v", status)
	}

	// No sidecar configured: lists no servers and reports disconnected.
	offline := NewConfigFileProvider("wireguard", "", "", "")
	if servers, err := offline.ListServers(context.Background()); err != nil || len(servers) != 0 {
		t.Fatalf("offline servers = %+v err=%v", servers, err)
	}
	if status, err := offline.Status(context.Background()); err != nil || status.State != StateDisconnected {
		t.Fatalf("offline status = %+v err=%v", status, err)
	}
	var apiErr *apierr.Error
	if err := offline.Connect(context.Background(), Server{ID: "Home"}); !errors.As(err, &apiErr) || apiErr.Code != "vpn_not_configured" || apiErr.Status != 400 {
		t.Fatalf("offline connect err = %v", err)
	}
}

func TestMullvadProviderRelaysAndSidecar(t *testing.T) {
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSONTest(t, w, map[string]any{"locations": map[string]any{
			"us-nyc": map[string]any{"country": "USA", "city": "New York", "hostname": "us-nyc-wg-101.relays.mullvad.net"},
			"se":     map[string]any{"country": "Sweden", "city": "Gothenburg"},
		}})
	}))
	defer relay.Close()
	original := mullvadRelayURL
	mullvadRelayURL = relay.URL
	defer func() { mullvadRelayURL = original }()

	var reject atomic.Bool
	var statusState atomic.Value
	statusState.Store("running")
	var connectBody map[string]any
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/vpn/connection":
			if r.Method == http.MethodPost {
				_ = json.NewDecoder(r.Body).Decode(&connectBody)
				if reject.Load() {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				statusState.Store("running")
				w.WriteHeader(http.StatusOK)
				return
			}
			if r.Method == http.MethodDelete {
				statusState.Store("stopped")
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
		case "/v1/vpn/status":
			writeJSONTest(t, w, map[string]any{"status": statusState.Load().(string)})
		case "/v1/publicip/ip":
			writeJSONTest(t, w, map[string]any{"public_ip": "203.0.113.9"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sidecar.Close()

	provider := NewMullvadProvider(MullvadOptions{SidecarURL: sidecar.URL, SidecarKey: "key", Account: "acct-1"})
	if provider.ID() != "mullvad" || provider.Label() != "Mullvad" || provider.Protocol() != "wireguard" {
		t.Fatalf("mullvad metadata = %s %s %s", provider.ID(), provider.Label(), provider.Protocol())
	}
	servers, err := provider.ListServers(context.Background())
	if err != nil || len(servers) != 2 {
		t.Fatalf("mullvad servers = %+v err=%v", servers, err)
	}
	if servers[0].ID != "se" || servers[0].Name != "Sweden - Gothenburg" || servers[0].Hostname != "us-se-wg-001" {
		t.Fatalf("mullvad server se = %+v", servers[0])
	}
	if servers[1].ID != "us-nyc" || servers[1].Name != "USA - New York" || servers[1].Hostname != "us-nyc-wg-101.relays.mullvad.net" {
		t.Fatalf("mullvad server us = %+v", servers[1])
	}
	if err := provider.Connect(context.Background(), servers[1]); err != nil {
		t.Fatalf("mullvad connect: %v", err)
	}
	if connectBody["provider"] != "mullvad" || connectBody["account"] != "acct-1" {
		t.Fatalf("mullvad connect body = %v", connectBody)
	}
	wireguardBody, _ := connectBody["wireguard"].(map[string]any)
	if wireguardBody["hostname"] != "us-nyc-wg-101.relays.mullvad.net" {
		t.Fatalf("mullvad wireguard body = %v", connectBody)
	}
	status, _ := provider.Status(context.Background())
	if status.State != StateConnected {
		t.Fatalf("mullvad status = %+v", status)
	}
	ip, _ := provider.PublicIP(context.Background())
	if ip != "203.0.113.9" {
		t.Fatalf("mullvad public ip = %q", ip)
	}
	if err := provider.Disconnect(context.Background()); err != nil {
		t.Fatalf("mullvad disconnect: %v", err)
	}
	status, _ = provider.Status(context.Background())
	if status.State != StateDisconnected {
		t.Fatalf("mullvad disconnected status = %+v", status)
	}
	reject.Store(true)
	var apiErr *apierr.Error
	if err := provider.Connect(context.Background(), servers[0]); !errors.As(err, &apiErr) || apiErr.Code != "vpn_connect_failed" || apiErr.Status != 502 {
		t.Fatalf("mullvad reject err = %v", err)
	}

	// Empty relay list falls back to built-in servers.
	emptyRelay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSONTest(t, w, map[string]any{"locations": map[string]any{}})
	}))
	defer emptyRelay.Close()
	mullvadRelayURL = emptyRelay.URL
	fallback, err := NewMullvadProvider(MullvadOptions{}).ListServers(context.Background())
	if err != nil || len(fallback) != 3 || fallback[0].ID != "usa-nyc-wg-101" {
		t.Fatalf("mullvad fallback = %+v err=%v", fallback, err)
	}
	// No sidecar: status is disconnected, connect reports not configured.
	noSidecar := NewMullvadProvider(MullvadOptions{})
	if status, err := noSidecar.Status(context.Background()); err != nil || status.State != StateDisconnected {
		t.Fatalf("mullvad no sidecar status = %+v err=%v", status, err)
	}
	if err := noSidecar.Connect(context.Background(), fallback[0]); !errors.As(err, &apiErr) || apiErr.Code != "vpn_not_configured" {
		t.Fatalf("mullvad no sidecar connect err = %v", err)
	}
}

func TestEmbeddedProviderControlAPI(t *testing.T) {
	var lastPath, lastToken string
	var lastConfigBody map[string]any
	var upStatus atomic.Int32
	upStatus.Store(200)
	var statusPayload atomic.Value
	statusPayload.Store(map[string]any{
		"state": "connected", "endpoint": "198.51.100.4:51820", "killswitch": true,
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		lastToken = r.Header.Get("x-whydah-vpn-token")
		switch r.URL.Path {
		case "/v1/up":
			code := int(upStatus.Load())
			if code != 200 {
				w.WriteHeader(code)
				return
			}
			writeJSONTest(t, w, map[string]any{"ok": true})
		case "/v1/config":
			_ = json.NewDecoder(r.Body).Decode(&lastConfigBody)
			if code := int(upStatus.Load()); code != 200 {
				w.WriteHeader(code)
				return
			}
			writeJSONTest(t, w, map[string]any{"ok": true})
		case "/v1/down":
			writeJSONTest(t, w, map[string]any{"ok": true})
		case "/v1/status":
			writeJSONTest(t, w, statusPayload.Load())
		case "/v1/publicip":
			writeJSONTest(t, w, map[string]any{"ip": "198.51.100.4"})
		case "/v1/azire/portforward":
			writeJSONTest(t, w, map[string]any{"port": 51820, "expiresAt": 1700000000000, "internalIpv4": "10.66.0.2"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	provider := NewEmbeddedProvider(EmbeddedOptions{URL: server.URL, Token: "control-token"})
	servers, err := provider.ListServers(context.Background())
	if err != nil || len(servers) != 1 || servers[0].ID != "configured" || servers[0].Hostname != "wg0" {
		t.Fatalf("embedded servers = %+v err=%v", servers, err)
	}
	status, err := provider.Status(context.Background())
	if err != nil || status.State != StateConnected || status.Server == nil ||
		status.Server.Name != "198.51.100.4:51820" || status.Server.Hostname != "198.51.100.4" ||
		status.Isolated == nil || !*status.Isolated || lastToken != "control-token" || lastPath != "/v1/status" {
		t.Fatalf("embedded status = %+v err=%v token=%s", status, err, lastToken)
	}
	ip, err := provider.PublicIP(context.Background())
	if err != nil || ip != "198.51.100.4" {
		t.Fatalf("embedded public ip = %q err=%v", ip, err)
	}
	if err := provider.ConnectWithConfig(context.Background(), "config-text", ScopeTorrent); err != nil {
		t.Fatalf("embedded connect with config: %v", err)
	}
	if lastConfigBody["config"] != "config-text" || lastConfigBody["scope"] != "torrent" {
		t.Fatalf("embedded config body = %v", lastConfigBody)
	}
	if err := provider.Connect(context.Background(), servers[0]); err != nil {
		t.Fatalf("embedded connect: %v", err)
	}
	if err := provider.Disconnect(context.Background()); err != nil {
		t.Fatalf("embedded disconnect: %v", err)
	}
	result, err := provider.AzirePortForward(context.Background(), "token", "10.66.0.2")
	if err != nil || result.Port != 51820 || result.InternalIPv4 != "10.66.0.2" || result.ExpiresAt != 1700000000000 {
		t.Fatalf("embedded azire = %+v err=%v", result, err)
	}
	// HTTP failures surface as Whydah http_error (502) and connectWithConfig
	// wraps them with vpn_connect_failed.
	upStatus.Store(500)
	var apiErr *apierr.Error
	if err := provider.Connect(context.Background(), servers[0]); !errors.As(err, &apiErr) || apiErr.Code != "http_error" || apiErr.Status != 502 {
		t.Fatalf("embedded connect HTTP error = %v", err)
	}
	if err := provider.ConnectWithConfig(context.Background(), "x", ScopeBoth); !errors.As(err, &apiErr) ||
		apiErr.Code != "vpn_connect_failed" || apiErr.Status != 502 ||
		!strings.Contains(apiErr.Message, "Could not start the tunnel: HTTP 500 from") {
		t.Fatalf("embedded connectWithConfig HTTP error = %v", err)
	}
	upStatus.Store(200)
	failing := NewEmbeddedProvider(EmbeddedOptions{URL: "http://127.0.0.1:1", Token: "t"})
	status, err = failing.Status(context.Background())
	if err != nil || status.State != StateError || status.LastError == "" {
		t.Fatalf("embedded unreachable status = %+v err=%v", status, err)
	}
	if ip, err := failing.PublicIP(context.Background()); err != nil || ip != "" {
		t.Fatalf("embedded unreachable public ip = %q err=%v", ip, err)
	}
}

type fakeTorrentClient struct {
	id      string
	kind    string
	port    int
	setErr  error
	applied int
}

func (f *fakeTorrentClient) ID() string   { return f.id }
func (f *fakeTorrentClient) Kind() string { return f.kind }
func (f *fakeTorrentClient) SetListenPort(ctx context.Context, port int) error {
	f.applied++
	if f.setErr != nil {
		return f.setErr
	}
	f.port = port
	return nil
}

func TestServiceStatusConnectDisconnectLeak(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := testLogger()
	box := testSecrets(t)
	bus := events.New(raw, logger)

	var state atomic.Value
	state.Store("disconnected")
	var configBody map[string]any
	var publicIP atomic.Value
	publicIP.Store("203.0.113.10")
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/config":
			_ = json.NewDecoder(r.Body).Decode(&configBody)
			state.Store("connected")
			writeJSONTest(t, w, map[string]any{"ok": true})
		case "/v1/down":
			state.Store("disconnected")
			writeJSONTest(t, w, map[string]any{"ok": true})
		case "/v1/status":
			writeJSONTest(t, w, map[string]any{
				"state": state.Load().(string), "endpoint": "198.51.100.4:51820", "killswitch": true,
			})
		case "/v1/publicip":
			writeJSONTest(t, w, map[string]any{"ip": publicIP.Load().(string)})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer control.Close()
	registry, err := NewRegistry(logger, RegistryOptions{ControlURL: control.URL, ControlToken: "token"})
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if ids := registry.IDs(); len(ids) != 4 || ids[0] != "mullvad" || ids[1] != "wireguard" || ids[2] != "openvpn" || ids[3] != "embedded" {
		t.Fatalf("registry ids = %v", ids)
	}
	service := NewService(Options{
		DB: raw, Registry: registry, Logger: logger, Secrets: box, Events: bus,
		IsolationVerified: func() bool { return true },
	})

	status, err := service.Status(ctx, true)
	if err != nil || status.State != StateDisconnected || status.Provider != nil || status.IsolationVerified {
		t.Fatalf("no config status = %+v err=%v", status, err)
	}
	leak, err := service.TestLeak(ctx)
	if err != nil || leak.Isolated || leak.PublicIP != nil || leak.Detail != "No VPN configured" {
		t.Fatalf("no config leak = %+v err=%v", leak, err)
	}
	if err := service.Connect(ctx, "", ""); err == nil || err.Error() != "No VPN provider is configured" {
		t.Fatalf("connect without config err = %v", err)
	}
	if err := service.Disconnect(ctx); err != nil {
		t.Fatalf("disconnect without config: %v", err)
	}

	configText := "[Interface]\nAddress = 10.66.0.2/32\n"
	configEnc, err := box.EncryptString(configText)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO vpn_configs (id, provider, protocol, config_enc, scope, enabled, auto_reconnect) VALUES ('vpn-1', 'embedded', 'wireguard', ?, 'both', 1, 1)`, configEnc); err != nil {
		t.Fatalf("insert vpn config: %v", err)
	}
	// Unknown provider yields an error status without touching config.
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET provider = 'nope' WHERE id = 'vpn-1'`); err != nil {
		t.Fatal(err)
	}
	status, err = service.Status(ctx, true)
	if err != nil || status.State != StateError || status.LastError != `Unknown VPN provider "nope"` || status.Provider == nil || *status.Provider != "nope" {
		t.Fatalf("unknown provider status = %+v err=%v", status, err)
	}
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET provider = 'embedded' WHERE id = 'vpn-1'`); err != nil {
		t.Fatal(err)
	}

	if err := service.Connect(ctx, "", ""); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if configBody["config"] != configText || configBody["scope"] != "both" {
		t.Fatalf("connect config body = %v", configBody)
	}
	// Poll emitted vpn.connected for the transition.
	var eventType, payload string
	if err := raw.QueryRow(ctx, `SELECT type, payload FROM events_outbox WHERE type = 'vpn.connected'`).Scan(&eventType, &payload); err != nil {
		t.Fatalf("read connected event: %v", err)
	}
	if !strings.Contains(payload, `"provider":"embedded"`) || !strings.Contains(payload, `"publicIp":"203.0.113.10"`) {
		t.Fatalf("connected payload = %s", payload)
	}
	status, err = service.Status(ctx, true)
	if err != nil || status.State != StateConnected || status.PublicIP != "203.0.113.10" ||
		status.Isolated == nil || !*status.Isolated || !status.IsolationVerified || status.Provider == nil || *status.Provider != "embedded" {
		t.Fatalf("connected status = %+v err=%v", status, err)
	}
	var storedServer string
	if err := raw.QueryRow(ctx, `SELECT server FROM vpn_configs WHERE id = 'vpn-1'`).Scan(&storedServer); err != nil || storedServer != "203.0.113.10" {
		t.Fatalf("stored server = %q err=%v", storedServer, err)
	}
	// Cache: within 10s and not forced, status stays.
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET server = NULL WHERE id = 'vpn-1'`); err != nil {
		t.Fatal(err)
	}
	state.Store("disconnected")
	cached, err := service.Status(ctx, false)
	if err != nil || cached.State != StateConnected {
		t.Fatalf("cached status = %+v err=%v", cached, err)
	}
	cached.Provider = nil // ensure changed provider field does not mutate service state
	cached.Isolated = nil // service state must be copied, not shared
	forced, err := service.Status(ctx, true)
	if err != nil || forced.State != StateDisconnected || forced.Provider == nil {
		t.Fatalf("forced status after state change = %+v err=%v", forced, err)
	}
	// The transition from connected -> disconnected was observed by Status, not
	// Poll, so no disconnect event/activity yet; restore connected and use Poll.
	state.Store("connected")
	if _, err := service.Status(ctx, true); err != nil {
		t.Fatal(err)
	}
	leak, err = service.TestLeak(ctx)
	if err != nil || !leak.Isolated || leak.PublicIP == nil || *leak.PublicIP != "203.0.113.10" ||
		leak.Detail != "Exit IP 203.0.113.10; download container has no route outside the tunnel." {
		t.Fatalf("connected leak = %+v err=%v", leak, err)
	}
	publicIP.Store("")
	leak, err = service.TestLeak(ctx)
	if err != nil || leak.Isolated || leak.PublicIP != nil ||
		leak.Detail != "Tunnel is up but the exit IP could not be read." {
		t.Fatalf("no ip leak = %+v err=%v", leak, err)
	}
	publicIP.Store("203.0.113.10")
	if err := service.Disconnect(ctx); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	var activityTitle, activityMessage, activityLevel, activityCategory string
	if err := raw.QueryRow(ctx,
		`SELECT title, message, level, category FROM activity WHERE category = 'vpn' AND title = 'VPN disconnected'`).
		Scan(&activityTitle, &activityMessage, &activityLevel, &activityCategory); err != nil {
		t.Fatalf("read disconnect activity: %v", err)
	}
	if activityMessage != "embedded is disconnected; protected downloads are paused" || activityLevel != "error" || activityCategory != "vpn" {
		t.Fatalf("disconnect activity = %s %s %s %s", activityTitle, activityMessage, activityLevel, activityCategory)
	}
	if err := raw.QueryRow(ctx, `SELECT type, payload FROM events_outbox WHERE type = 'vpn.disconnected'`).Scan(&eventType, &payload); err != nil {
		t.Fatalf("read disconnected event: %v", err)
	}
	if !strings.Contains(payload, `"provider":"embedded"`) || !strings.Contains(payload, `"since":`) {
		t.Fatalf("disconnected payload = %s", payload)
	}
	// TestLeak when tunnel is down and when isolation is unverified.
	leak, _ = service.TestLeak(ctx)
	if leak.Isolated || leak.Detail != "Tunnel is down - protected traffic must be blocked by the container network policy." {
		t.Fatalf("down leak = %+v", leak)
	}
	state.Store("connected")
	notIsolated := NewService(Options{
		DB: raw, Registry: registry, Logger: logger, Secrets: box, Events: bus,
		IsolationVerified: func() bool { return false },
	})
	leak, err = notIsolated.TestLeak(ctx)
	if err != nil || leak.Isolated ||
		leak.Detail != "Tunnel is up but the deployment does not report a network-isolated download container. Traffic protection cannot be verified." {
		t.Fatalf("not isolated leak = %+v err=%v", leak, err)
	}
	if _, err := raw.Exec(ctx, `DELETE FROM vpn_configs`); err != nil {
		t.Fatal(err)
	}
	if err := service.Connect(ctx, "", ""); err == nil || err.Error() != "No VPN provider is configured" {
		t.Fatalf("connect after config removal err = %v", err)
	}
}

func TestPortForwardRequestAndEnsureFresh(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := testLogger()
	box := testSecrets(t)

	var port atomic.Int32
	port.Store(51820)
	var expires atomic.Int64
	expires.Store(time.Now().Add(8 * 24 * time.Hour).UnixMilli())
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/azire/portforward" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeJSONTest(t, w, map[string]any{
			"port": port.Load(), "expiresAt": expires.Load(), "internalIpv4": "10.66.0.2",
		})
	}))
	defer control.Close()
	registry, err := NewRegistry(logger, RegistryOptions{ControlURL: control.URL, ControlToken: "token"})
	if err != nil {
		t.Fatal(err)
	}
	torrent := &fakeTorrentClient{id: "qbt", kind: "torrent"}
	usenet := &fakeTorrentClient{id: "sab", kind: "usenet"}
	pf := NewPortForward(PortForwardOptions{
		DB: raw, Logger: logger, Secrets: box, Registry: registry,
		Clients: func() []PortForwardClient { return []PortForwardClient{torrent, usenet} },
	})

	status, err := pf.Status(ctx)
	if err != nil || status.Provider != nil || status.HasToken || status.Port != nil {
		t.Fatalf("empty status = %+v err=%v", status, err)
	}
	var apiErr *apierr.Error
	if _, err := pf.Request(ctx); !errors.As(err, &apiErr) || apiErr.Code != "vpn_not_configured" || apiErr.Status != 400 {
		t.Fatalf("request without config err = %v", err)
	}
	tokenEnc, err := box.EncryptString("azire-token")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO vpn_configs (id, provider, protocol, scope, enabled, port_provider, port_token_enc, port_internal_ipv4)
		 VALUES ('vpn-1', 'embedded', 'wireguard', 'torrent', 1, 'azire', ?, '10.66.0.2')`, tokenEnc); err != nil {
		t.Fatal(err)
	}

	fresh, err := pf.EnsureFresh(ctx)
	if err != nil || fresh == nil || fresh.Port != 51820 || fresh.ExpiresAt != expires.Load() || fresh.InternalIPv4 != "10.66.0.2" {
		t.Fatalf("ensure fresh = %+v err=%v", fresh, err)
	}
	if torrent.port != 51820 || torrent.applied != 1 || usenet.applied != 0 {
		t.Fatalf("listen port applied torrent=%d usenet=%d", torrent.applied, usenet.applied)
	}
	status, err = pf.Status(ctx)
	if err != nil || status.Provider == nil || *status.Provider != "azire" || !status.HasToken ||
		status.Port == nil || *status.Port != 51820 || status.ExpiresAt == nil || *status.ExpiresAt != expires.Load() ||
		status.UpdatedAt == nil || *status.UpdatedAt == 0 {
		t.Fatalf("status after request = %+v err=%v", status, err)
	}
	var title, message string
	if err := raw.QueryRow(ctx, `SELECT title, message FROM activity WHERE category = 'vpn'`).Scan(&title, &message); err != nil {
		t.Fatalf("read port forward activity: %v", err)
	}
	if title != "AzireVPN forwarded port 51820" || !strings.Contains(message, "Inbound peer port 51820 applied to qBittorrent (expires ") {
		t.Fatalf("port forward activity = %s / %s", title, message)
	}
	// Port still has more than a week left: EnsureFresh is a no-op.
	medium, err := pf.EnsureFresh(ctx)
	if err != nil || medium != nil || torrent.applied != 1 {
		t.Fatalf("ensure fresh still valid = %+v err=%v applied=%d", medium, err, torrent.applied)
	}
	// Almost expired: renews with a new port (and adds an activity row).
	expires.Store(time.Now().Add(24 * time.Hour).UnixMilli())
	port.Store(51821)
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET port_expires_at = ? WHERE id = 'vpn-1'`, expires.Load()); err != nil {
		t.Fatal(err)
	}
	renewed, err := pf.EnsureFresh(ctx)
	if err != nil || renewed == nil || renewed.Port != 51821 || torrent.port != 51821 || torrent.applied != 2 {
		t.Fatalf("ensure fresh renewed = %+v err=%v port=%d applied=%d", renewed, err, torrent.port, torrent.applied)
	}
	// A client error while applying the port is swallowed.
	torrent.setErr = fmt.Errorf("client unavailable")
	port.Store(51822)
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET port_expires_at = ? WHERE id = 'vpn-1'`, time.Now().Add(24*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	renewed, err = pf.EnsureFresh(ctx)
	if err != nil || renewed == nil || renewed.Port != 51822 || torrent.applied != 3 {
		t.Fatalf("ensure fresh client error = %+v err=%v", renewed, err)
	}
	// Missing token/unsupported provider/address errors.
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET port_token_enc = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := pf.Request(ctx); !errors.As(err, &apiErr) || apiErr.Code != "azire_token_missing" {
		t.Fatalf("missing token err = %v", err)
	}
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET port_token_enc = ?, port_provider = 'other'`, tokenEnc); err != nil {
		t.Fatal(err)
	}
	if _, err := pf.Request(ctx); !errors.As(err, &apiErr) || apiErr.Code != "vpn_port_forward_unsupported" {
		t.Fatalf("unsupported provider err = %v", err)
	}
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET port_provider = 'azire', port_internal_ipv4 = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := pf.Request(ctx); !errors.As(err, &apiErr) || apiErr.Code != "azire_address_missing" {
		t.Fatalf("missing address err = %v", err)
	}
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET port_provider = NULL`); err != nil {
		t.Fatal(err)
	}
	if status, err := pf.EnsureFresh(ctx); err != nil || status != nil {
		t.Fatalf("ensure fresh non-azire = %+v err=%v", status, err)
	}
	if got := configIPv4("[Interface]\nAddress = 10.66.0.2, fd00::2/128\n"); got == nil || *got != "10.66.0.2" {
		t.Fatalf("configIPv4 = %v", got)
	}
	if got := configIPv4("[Interface]\nAddress = 10.66.0.2/32\n"); got != nil {
		t.Fatalf("configIPv4 CIDR should not match bare IPv4 = %v", got)
	}
	if got := configIPv4("[Interface]\nDNS = 1.1.1.1\n"); got != nil {
		t.Fatalf("configIPv4 no address = %v", got)
	}
	// Registry without embedded provider (or a non-embedded adapter at that
	// id) cannot do managed port forwarding.
	noControl, err := NewRegistry(logger, RegistryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `UPDATE vpn_configs SET port_provider = 'azire', port_internal_ipv4 = '10.66.0.2'`); err != nil {
		t.Fatal(err)
	}
	pfNoControl := NewPortForward(PortForwardOptions{DB: raw, Logger: logger, Secrets: box, Registry: noControl})
	if _, err := pfNoControl.Request(ctx); !errors.As(err, &apiErr) || apiErr.Code != "vpn_port_forward_unsupported" {
		t.Fatalf("no embedded provider err = %v", err)
	}
}
