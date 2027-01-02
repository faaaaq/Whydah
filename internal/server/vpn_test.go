package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/auth"
)

func TestVPNModuleDisabledRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()

	status := h.call("GET", "/api/v1/vpn/status", nil, s, nil)
	if status.status != 200 || status.body["state"] != "disabled" ||
		status.body["provider"] != nil || status.body["isolationVerified"] != false {
		t.Fatalf("disabled vpn status = %d %s", status.status, status.rawBody)
	}
	providers := h.call("GET", "/api/v1/vpn/providers", nil, s, nil)
	if providers.status != 400 || errCode(providers.body) != "bad_request" ||
		errMessage(providers.body) != "The VPN module is not enabled in this deployment" {
		t.Fatalf("disabled providers = %d %s", providers.status, providers.rawBody)
	}
	for _, path := range []string{"/api/v1/vpn/servers", "/api/v1/config/vpn", "/api/v1/config/vpn/port-forwarding"} {
		res := h.call("GET", path, nil, s, nil)
		if res.status != 400 || errMessage(res.body) != "The VPN module is not enabled in this deployment" {
			t.Fatalf("GET %s = %d %s", path, res.status, res.rawBody)
		}
	}
	save := h.call("POST", "/api/v1/config/vpn", map[string]any{
		"provider": "embedded", "config": "x",
	}, s, nil)
	if save.status != 400 || errMessage(save.body) != "The VPN module is not enabled in this deployment" {
		t.Fatalf("disabled save = %d %s", save.status, save.rawBody)
	}
	connect := h.call("POST", "/api/v1/vpn/connect", map[string]any{}, s, nil)
	if connect.status != 400 || errMessage(connect.body) != "The VPN module is not enabled in this deployment" {
		t.Fatalf("disabled connect = %d %s", connect.status, connect.rawBody)
	}
	leak := h.call("POST", "/api/v1/vpn/test-leak", nil, s, nil)
	if leak.status != 400 || errMessage(leak.body) != "The VPN module is not enabled in this deployment" {
		t.Fatalf("disabled leak = %d %s", leak.status, leak.rawBody)
	}
	clear := h.call("DELETE", "/api/v1/config/vpn/port-forwarding", nil, s, nil)
	if clear.status != 400 || errMessage(clear.body) != "The VPN module is not enabled in this deployment" {
		t.Fatalf("disabled clear port forward = %d %s", clear.status, clear.rawBody)
	}
	remove := h.call("DELETE", "/api/v1/config/vpn/vpn-1", nil, s, nil)
	if remove.status != 400 || errMessage(remove.body) != "The VPN module is not enabled in this deployment" {
		t.Fatalf("disabled delete = %d %s", remove.status, remove.rawBody)
	}

	dashboard := h.call("GET", "/api/v1/dashboard", nil, s, nil)
	dashVPN, _ := dashboard.body["vpn"].(map[string]any)
	if dashboard.status != 200 || dashVPN == nil || dashVPN["state"] != "disabled" {
		t.Fatalf("dashboard vpn = %d %s", dashboard.status, dashboard.rawBody)
	}
	health := h.call("GET", "/api/v1/system/health", nil, s, nil)
	healthVPN, _ := health.body["vpn"].(map[string]any)
	if health.status != 200 || healthVPN == nil || healthVPN["state"] != "disabled" {
		t.Fatalf("health vpn = %d %s", health.status, health.rawBody)
	}
	alerts, _ := health.body["alerts"].([]any)
	for _, alert := range alerts {
		if entry, ok := alert.(map[string]any); ok && strings.Contains(entry["message"].(string), "VPN") {
			t.Fatalf("disabled module should not alert about VPN: %v", entry)
		}
	}
}

func TestVPNConfigConnectForwardingAndLeak(t *testing.T) {
	var state atomic.Value
	state.Store("disconnected")
	var lastConfig map[string]any
	var portCalls atomic.Int32
	var publicIP atomic.Value
	publicIP.Store("203.0.113.5")
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-whydah-vpn-token") != "control-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/config":
			_ = json.NewDecoder(r.Body).Decode(&lastConfig)
			state.Store("connected")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/down":
			state.Store("disconnected")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": state.Load().(string), "endpoint": "198.51.100.4:51820", "killswitch": true,
			})
		case "/v1/publicip":
			_ = json.NewEncoder(w).Encode(map[string]any{"ip": publicIP.Load().(string)})
		case "/v1/azire/portforward":
			call := portCalls.Add(1)
			port := int(51819 + call)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"port": port, "expiresAt": time.Now().Add(8 * 24 * time.Hour).UnixMilli(), "internalIpv4": "10.66.0.2",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer control.Close()

	env := map[string]string{
		"WHYDAH_EMBEDDED_ENGINES":  "1",
		"WHYDAH_VPN_EMBEDDED":      "1",
		"WHYDAH_VPN_CONTROL_URL":   control.URL,
		"WHYDAH_VPN_CONTROL_TOKEN": "control-secret",
	}
	h := newHarnessWithEnv(t, nil, env)
	s := h.setupAdmin()
	ctx := context.Background()

	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "reader", Password: "password123", Role: auth.RoleReadonly, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatalf("create reader: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	reader := loginAs(t, h, "reader", "password123")

	providers := h.call("GET", "/api/v1/vpn/providers", nil, s, nil)
	providerRows, ok := providers.body2()
	if providers.status != 200 || !ok || len(providerRows) != 4 {
		t.Fatalf("providers = %d %s", providers.status, providers.rawBody)
	}
	providerIDs := []string{}
	for _, row := range providerRows {
		entry, _ := row.(map[string]any)
		providerIDs = append(providerIDs, entry["id"].(string))
		if entry["label"] == "" || entry["protocol"] == "" {
			t.Fatalf("provider row = %v", entry)
		}
	}
	if strings.Join(providerIDs, ",") != "mullvad,wireguard,openvpn,embedded" {
		t.Fatalf("provider ids = %v", providerIDs)
	}
	providersWorker := h.call("GET", "/api/v1/vpn/providers", nil, worker, nil)
	if providersWorker.status != 200 {
		t.Fatalf("worker providers = %d %s", providersWorker.status, providersWorker.rawBody)
	}
	providersReader := h.call("GET", "/api/v1/vpn/providers", nil, reader, nil)
	if providersReader.status != 200 {
		t.Fatalf("reader providers = %d %s", providersReader.status, providersReader.rawBody)
	}

	servers := h.call("GET", "/api/v1/vpn/servers", nil, s, nil)
	if servers.status != 200 || strings.TrimSpace(string(servers.rawBody)) != "[]" {
		t.Fatalf("servers without config = %d %s", servers.status, servers.rawBody)
	}
	status := h.call("GET", "/api/v1/vpn/status", nil, s, nil)
	if status.status != 200 || status.body["state"] != "disconnected" ||
		status.body["provider"] != nil || status.body["isolationVerified"] != false {
		t.Fatalf("initial status = %d %s", status.status, status.rawBody)
	}
	configs := h.call("GET", "/api/v1/config/vpn", nil, s, nil)
	if configs.status != 200 || strings.TrimSpace(string(configs.rawBody)) != "[]" {
		t.Fatalf("empty configs = %d %s", configs.status, configs.rawBody)
	}

	// Port forwarding before a VPN exists.
	noConfig := h.call("POST", "/api/v1/config/vpn/port-forwarding", nil, s, nil)
	if noConfig.status != 400 || errCode(noConfig.body) != "vpn_not_configured" ||
		errMessage(noConfig.body) != "Configure a VPN before requesting a forwarded port" {
		t.Fatalf("port forward without config = %d %s", noConfig.status, noConfig.rawBody)
	}

	// Validation and role checks.
	badProvider := h.call("POST", "/api/v1/config/vpn", map[string]any{"provider": "nope"}, s, nil)
	if badProvider.status != 400 || errCode(badProvider.body) != "validation_error" {
		t.Fatalf("bad vpn provider = %d %s", badProvider.status, badProvider.rawBody)
	}
	missingProvider := h.call("POST", "/api/v1/config/vpn", map[string]any{}, s, nil)
	if missingProvider.status != 400 || errCode(missingProvider.body) != "validation_error" {
		t.Fatalf("missing vpn provider = %d %s", missingProvider.status, missingProvider.rawBody)
	}
	badPF := h.call("POST", "/api/v1/config/vpn", map[string]any{
		"provider": "embedded", "portForwarding": map[string]any{"provider": "other"},
	}, s, nil)
	if badPF.status != 400 || errCode(badPF.body) != "validation_error" || !strings.Contains(string(badPF.rawBody), `expected \"azire\"`) {
		t.Fatalf("bad port forwarding provider = %d %s", badPF.status, badPF.rawBody)
	}
	forbiddenSave := h.call("POST", "/api/v1/config/vpn", map[string]any{"provider": "embedded"}, worker, nil)
	if forbiddenSave.status != 403 || errCode(forbiddenSave.body) != "forbidden" {
		t.Fatalf("worker save config = %d %s", forbiddenSave.status, forbiddenSave.rawBody)
	}

	configText := "[Interface]\nAddress = 10.66.0.2\nPrivateKey = secret-key\n"
	saved := h.call("POST", "/api/v1/config/vpn", map[string]any{
		"provider": "embedded", "server": "home", "country": "Sweden", "config": configText,
		"scope": "both", "portForwarding": map[string]any{"token": "azire-secret"},
	}, s, nil)
	if saved.status != 200 {
		t.Fatalf("save vpn config = %d %s", saved.status, saved.rawBody)
	}
	configID, _ := saved.body["id"].(string)
	if !strings.HasPrefix(configID, "vpn-") {
		t.Fatalf("vpn config id = %q body=%s", configID, saved.rawBody)
	}

	// GET /config/vpn returns the snake_case row with secrets hidden.
	list := h.call("GET", "/api/v1/config/vpn", nil, s, nil)
	if list.status != 200 {
		t.Fatalf("list vpn configs = %d %s", list.status, list.rawBody)
	}
	rows, ok := list.body2()
	if !ok || len(rows) != 1 {
		t.Fatalf("vpn config rows = %s", list.rawBody)
	}
	row, _ := rows[0].(map[string]any)
	if row["id"] != configID || row["provider"] != "embedded" || row["protocol"] != "wireguard" ||
		row["server"] != "home" || row["country"] != "Sweden" || row["scope"] != "both" ||
		row["auto_reconnect"].(float64) != 1 || row["port_provider"] != "azire" ||
		row["port_internal_ipv4"] != "10.66.0.2" || row["has_port_token"].(float64) != 1 ||
		row["forwarded_port"] != nil {
		t.Fatalf("vpn config row = %v", row)
	}
	if strings.Contains(string(list.rawBody), "secret-key") || strings.Contains(string(list.rawBody), "azire-secret") {
		t.Fatalf("vpn config list leaked secrets: %s", list.rawBody)
	}
	var configEnc, tokenEnc string
	if err := h.raw.QueryRow(ctx, `SELECT config_enc, port_token_enc FROM vpn_configs WHERE id = ?`, configID).Scan(&configEnc, &tokenEnc); err != nil {
		t.Fatalf("read encrypted vpn secrets: %v", err)
	}
	plainConfig, err := h.secrets.Decrypt(configEnc)
	if err != nil || string(plainConfig) != configText {
		t.Fatalf("config_enc decrypt = %q err=%v", plainConfig, err)
	}
	plainToken, err := h.secrets.Decrypt(tokenEnc)
	if err != nil || string(plainToken) != "azire-secret" {
		t.Fatalf("port_token_enc decrypt = %q err=%v", plainToken, err)
	}
	var enabledValue, autoReconnect int
	if err := h.raw.QueryRow(ctx, `SELECT enabled, auto_reconnect FROM vpn_configs WHERE id = ?`, configID).Scan(&enabledValue, &autoReconnect); err != nil || enabledValue != 1 || autoReconnect != 1 {
		t.Fatalf("vpn config defaults = %d %d err=%v", enabledValue, autoReconnect, err)
	}

	// Updating without a pasted config keeps the encrypted config and port
	// forwarding settings.
	updated := h.call("POST", "/api/v1/config/vpn", map[string]any{
		"id": configID, "provider": "embedded", "scope": "torrent",
	}, s, nil)
	if updated.status != 200 || updated.body["id"] != configID {
		t.Fatalf("update vpn config = %d %s", updated.status, updated.rawBody)
	}
	var keptConfigEnc, keptTokenEnc *string
	if err := h.raw.QueryRow(ctx, `SELECT config_enc, port_token_enc FROM vpn_configs WHERE id = ?`, configID).Scan(&keptConfigEnc, &keptTokenEnc); err != nil ||
		keptConfigEnc == nil || *keptConfigEnc != configEnc || keptTokenEnc == nil || *keptTokenEnc != tokenEnc {
		t.Fatalf("vpn config secrets not preserved: %v %v err=%v", keptConfigEnc, keptTokenEnc, err)
	}

	pfBefore := h.call("GET", "/api/v1/config/vpn/port-forwarding", nil, s, nil)
	if pfBefore.status != 200 || pfBefore.body["provider"] != "azire" ||
		pfBefore.body["internalIpv4"] != "10.66.0.2" || pfBefore.body["hasToken"] != true ||
		pfBefore.body["port"] != nil || pfBefore.body["expiresAt"] != nil || pfBefore.body["updatedAt"] != nil {
		t.Fatalf("port forward status before request = %d %s", pfBefore.status, pfBefore.rawBody)
	}
	pfForbidden := h.call("POST", "/api/v1/config/vpn/port-forwarding", nil, worker, nil)
	if pfForbidden.status != 403 || errCode(pfForbidden.body) != "forbidden" {
		t.Fatalf("worker port forward = %d %s", pfForbidden.status, pfForbidden.rawBody)
	}

	// Status now resolves the embedded provider and reports isolation.
	statusAfterSave := h.call("GET", "/api/v1/vpn/status", nil, s, nil)
	if statusAfterSave.status != 200 || statusAfterSave.body["state"] != "disconnected" ||
		statusAfterSave.body["provider"] != "embedded" || statusAfterSave.body["isolationVerified"] != true ||
		statusAfterSave.body["isolated"] != true {
		t.Fatalf("status after save = %d %s", statusAfterSave.status, statusAfterSave.rawBody)
	}
	servers = h.call("GET", "/api/v1/vpn/servers", nil, s, nil)
	serverRows, _ := servers.body2()
	if servers.status != 200 || len(serverRows) != 1 || serverRows[0].(map[string]any)["id"] != "configured" ||
		serverRows[0].(map[string]any)["name"] != "Configured tunnel" || serverRows[0].(map[string]any)["hostname"] != "wg0" {
		t.Fatalf("embedded servers = %d %s", servers.status, servers.rawBody)
	}

	// Connect uses the saved config + scope, reflects the connected status and
	// renews the forwarded port because none exists yet.
	connectForbidden := h.call("POST", "/api/v1/vpn/connect", map[string]any{}, worker, nil)
	if connectForbidden.status != 403 || errCode(connectForbidden.body) != "forbidden" {
		t.Fatalf("worker connect = %d %s", connectForbidden.status, connectForbidden.rawBody)
	}
	connected := h.call("POST", "/api/v1/vpn/connect", map[string]any{"country": "Sweden"}, s, nil)
	if connected.status != 200 {
		t.Fatalf("connect vpn = %d %s", connected.status, connected.rawBody)
	}
	if lastConfig["config"] != configText || lastConfig["scope"] != "torrent" {
		t.Fatalf("connect control body = %v", lastConfig)
	}
	if connected.body["state"] != "connected" || connected.body["provider"] != "embedded" ||
		connected.body["isolationVerified"] != true || connected.body["isolated"] != true ||
		connected.body["publicIp"] != "203.0.113.5" {
		t.Fatalf("connected status = %s", connected.rawBody)
	}
	connectedServer, _ := connected.body["server"].(map[string]any)
	if connectedServer == nil || connectedServer["id"] != "configured" ||
		connectedServer["name"] != "198.51.100.4:51820" || connectedServer["hostname"] != "198.51.100.4" {
		t.Fatalf("connected server = %v", connectedServer)
	}
	portForward, _ := connected.body["portForward"].(map[string]any)
	if portForward == nil || portForward["port"].(float64) != 51820 ||
		portForward["internalIpv4"] != "10.66.0.2" || portForward["expiresAt"].(float64) <= 0 {
		t.Fatalf("connect portForward = %v body=%s", portForward, connected.rawBody)
	}
	var auditTarget string
	if err := h.raw.QueryRow(ctx, `SELECT target FROM audit_log WHERE action = 'vpn.connect'`).Scan(&auditTarget); err != nil || auditTarget != "Sweden" {
		t.Fatalf("vpn.connect audit target = %q err=%v", auditTarget, err)
	}
	var eventPayload string
	if err := h.raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'vpn.connected'`).Scan(&eventPayload); err != nil {
		t.Fatalf("vpn.connected event: %v", err)
	}
	if !strings.Contains(eventPayload, `"provider":"embedded"`) || !strings.Contains(eventPayload, `"publicIp":"203.0.113.5"`) {
		t.Fatalf("vpn.connected payload = %s", eventPayload)
	}

	// Connected status refreshes the stored server IP and dashboard/health use
	// the live status.
	var storedServer string
	if err := h.raw.QueryRow(ctx, `SELECT server FROM vpn_configs WHERE id = ?`, configID).Scan(&storedServer); err != nil || storedServer != "203.0.113.5" {
		t.Fatalf("stored server ip = %q err=%v", storedServer, err)
	}
	dashboard := h.call("GET", "/api/v1/dashboard", nil, reader, nil)
	dashVPN, _ := dashboard.body["vpn"].(map[string]any)
	if dashboard.status != 200 || dashVPN == nil || dashVPN["state"] != "connected" || dashVPN["provider"] != "embedded" {
		t.Fatalf("dashboard vpn = %d %s", dashboard.status, dashboard.rawBody)
	}
	health := h.call("GET", "/api/v1/system/health", nil, worker, nil)
	healthVPN, _ := health.body["vpn"].(map[string]any)
	if health.status != 200 || healthVPN == nil || healthVPN["state"] != "connected" {
		t.Fatalf("health vpn = %d %s", health.status, health.rawBody)
	}
	alerts, _ := health.body["alerts"].([]any)
	for _, alert := range alerts {
		if entry, ok := alert.(map[string]any); ok && strings.Contains(entry["message"].(string), "VPN is not connected") {
			t.Fatalf("connected vpn should not alert: %v", entry)
		}
	}

	// Explicit port-forwarding request uses the next port and audits.
	pfRequest := h.call("POST", "/api/v1/config/vpn/port-forwarding", nil, s, nil)
	if pfRequest.status != 200 || pfRequest.body["port"].(float64) != 51821 ||
		pfRequest.body["internalIpv4"] != "10.66.0.2" {
		t.Fatalf("port forward request = %d %s", pfRequest.status, pfRequest.rawBody)
	}
	var pfAuditTarget string
	if err := h.raw.QueryRow(ctx, `SELECT target FROM audit_log WHERE action = 'vpn.port_forward'`).Scan(&pfAuditTarget); err != nil || pfAuditTarget != "51821" {
		t.Fatalf("vpn.port_forward audit target = %q err=%v", pfAuditTarget, err)
	}
	pfAfter := h.call("GET", "/api/v1/config/vpn/port-forwarding", nil, s, nil)
	if pfAfter.status != 200 || pfAfter.body["port"].(float64) != 51821 ||
		pfAfter.body["expiresAt"] == nil || pfAfter.body["updatedAt"] == nil {
		t.Fatalf("port forward status after request = %d %s", pfAfter.status, pfAfter.rawBody)
	}
	var forwardTitle, forwardMessage string
	if err := h.raw.QueryRow(ctx, `SELECT title, message FROM activity WHERE category = 'vpn' AND title LIKE 'AzireVPN forwarded port%' ORDER BY rowid DESC LIMIT 1`).Scan(&forwardTitle, &forwardMessage); err != nil || forwardTitle != "AzireVPN forwarded port 51821" {
		t.Fatalf("port forward activity = %s / %s err=%v", forwardTitle, forwardMessage, err)
	}
	if !strings.Contains(forwardMessage, "Inbound peer port 51821 applied to qBittorrent (expires ") {
		t.Fatalf("port forward message = %s", forwardMessage)
	}

	// Test leak: non-admin mutations are blocked by the app middleware
	// (matching Node), so only an admin session can reach the route.
	for name, nonAdmin := range map[string]session{"worker": worker, "reader": reader} {
		blocked := h.call("POST", "/api/v1/vpn/test-leak", nil, nonAdmin, nil)
		if blocked.status != 403 || errMessage(blocked.body) != "Your account is read-only" {
			t.Fatalf("%s test leak = %d %s", name, blocked.status, blocked.rawBody)
		}
	}
	leak := h.call("POST", "/api/v1/vpn/test-leak", nil, s, nil)
	if leak.status != 200 || leak.body["isolated"] != true || leak.body["publicIp"] != "203.0.113.5" ||
		leak.body["detail"] != "Exit IP 203.0.113.5; download container has no route outside the tunnel." {
		t.Fatalf("test leak = %d %s", leak.status, leak.rawBody)
	}

	// Clearing port forwarding wipes the columns and status.
	cleared := h.call("DELETE", "/api/v1/config/vpn/port-forwarding", nil, s, nil)
	if cleared.status != 200 || cleared.body["provider"] != nil || cleared.body["internalIpv4"] != nil ||
		cleared.body["hasToken"] != false || cleared.body["port"] != nil || cleared.body["expiresAt"] != nil || cleared.body["updatedAt"] != nil {
		t.Fatalf("cleared port forward = %d %s", cleared.status, cleared.rawBody)
	}
	pfAfterClear := h.call("POST", "/api/v1/config/vpn/port-forwarding", nil, s, nil)
	if pfAfterClear.status != 400 || errCode(pfAfterClear.body) != "vpn_port_forward_unsupported" ||
		errMessage(pfAfterClear.body) != "The active VPN does not support managed port forwarding" {
		t.Fatalf("port forward after clear = %d %s", pfAfterClear.status, pfAfterClear.rawBody)
	}

	// Disconnect drains the tunnel and writes activity/event/audit.
	disconnected := h.call("POST", "/api/v1/vpn/disconnect", nil, s, nil)
	if disconnected.status != 200 || disconnected.body["state"] != "disconnected" ||
		disconnected.body["provider"] != "embedded" {
		t.Fatalf("disconnect vpn = %d %s", disconnected.status, disconnected.rawBody)
	}
	var disconnectActivity string
	if err := h.raw.QueryRow(ctx, `SELECT message FROM activity WHERE category = 'vpn' AND title = 'VPN disconnected'`).Scan(&disconnectActivity); err != nil ||
		disconnectActivity != "embedded is disconnected; protected downloads are paused" {
		t.Fatalf("disconnect activity = %q err=%v", disconnectActivity, err)
	}
	if err := h.raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'vpn.disconnected'`).Scan(&eventPayload); err != nil ||
		!strings.Contains(eventPayload, `"provider":"embedded"`) || !strings.Contains(eventPayload, `"since":`) {
		t.Fatalf("vpn.disconnected event = %s err=%v", eventPayload, err)
	}
	var disconnectTarget *string
	if err := h.raw.QueryRow(ctx, `SELECT target FROM audit_log WHERE action = 'vpn.disconnect'`).Scan(&disconnectTarget); err != nil || disconnectTarget != nil {
		t.Fatalf("vpn.disconnect audit target = %v err=%v", disconnectTarget, err)
	}

	// Status while disconnected is down and leak test reports the down tunnel.
	downLeak := h.call("POST", "/api/v1/vpn/test-leak", nil, s, nil)
	if downLeak.status != 200 || downLeak.body["isolated"] != false ||
		downLeak.body["detail"] != "Tunnel is down - protected traffic must be blocked by the container network policy." {
		t.Fatalf("down leak = %d %s", downLeak.status, downLeak.rawBody)
	}

	// Saving with portForwarding.enabled=false clears the forwarded-port columns.
	if _, err := h.raw.Exec(ctx,
		`UPDATE vpn_configs SET port_provider = 'azire', port_internal_ipv4 = '10.66.0.2', port_token_enc = ?, forwarded_port = 1234, port_expires_at = 1, port_updated_at = 1 WHERE id = ?`,
		tokenEnc, configID); err != nil {
		t.Fatalf("seed port forward columns: %v", err)
	}
	disabledPF := h.call("POST", "/api/v1/config/vpn", map[string]any{
		"id": configID, "provider": "embedded", "portForwarding": map[string]any{"enabled": false},
	}, s, nil)
	if disabledPF.status != 200 {
		t.Fatalf("disable port forwarding = %d %s", disabledPF.status, disabledPF.rawBody)
	}
	var portProvider, portIPv4, portToken *string
	var forwardedPort, portExpires, portUpdated *int64
	if err := h.raw.QueryRow(ctx,
		`SELECT port_provider, port_internal_ipv4, port_token_enc, forwarded_port, port_expires_at, port_updated_at FROM vpn_configs WHERE id = ?`, configID).
		Scan(&portProvider, &portIPv4, &portToken, &forwardedPort, &portExpires, &portUpdated); err != nil ||
		portProvider != nil || portIPv4 != nil || portToken != nil || forwardedPort != nil || portExpires != nil || portUpdated != nil {
		t.Fatalf("disabled port forwarding columns = %v %v %v %v %v %v err=%v", portProvider, portIPv4, portToken, forwardedPort, portExpires, portUpdated, err)
	}

	// Saving a changed config clears the forwarded port.
	if _, err := h.raw.Exec(ctx,
		`UPDATE vpn_configs SET port_provider = 'azire', forwarded_port = 4444, port_expires_at = 99, port_updated_at = 99 WHERE id = ?`, configID); err != nil {
		t.Fatalf("seed forwarded port: %v", err)
	}
	changed := h.call("POST", "/api/v1/config/vpn", map[string]any{
		"id": configID, "provider": "embedded", "config": "[Interface]\nAddress = 10.66.0.3\n",
	}, s, nil)
	if changed.status != 200 {
		t.Fatalf("changed config = %d %s", changed.status, changed.rawBody)
	}
	if err := h.raw.QueryRow(ctx, `SELECT forwarded_port, port_expires_at, port_updated_at FROM vpn_configs WHERE id = ?`, configID).
		Scan(&forwardedPort, &portExpires, &portUpdated); err != nil || forwardedPort != nil || portExpires != nil || portUpdated != nil {
		t.Fatalf("changed config forwarded columns = %v %v %v err=%v", forwardedPort, portExpires, portUpdated, err)
	}

	// Delete: active config disconnects first, removes the row.
	state.Store("connected")
	if _, err := h.raw.Exec(ctx, `UPDATE vpn_configs SET enabled = 1, config_enc = ? WHERE id = ?`, configEnc, configID); err != nil {
		t.Fatal(err)
	}
	deleted := h.call("DELETE", "/api/v1/config/vpn/"+configID, nil, s, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete vpn config = %d %s", deleted.status, deleted.rawBody)
	}
	var count int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM vpn_configs`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("vpn config count after delete = %d err=%v", count, err)
	}
	afterDelete := h.call("GET", "/api/v1/vpn/status", nil, s, nil)
	if afterDelete.status != 200 || afterDelete.body["state"] != "disconnected" ||
		afterDelete.body["provider"] != nil || afterDelete.body["isolationVerified"] != false {
		t.Fatalf("status after delete = %d %s", afterDelete.status, afterDelete.rawBody)
	}
	missingDelete := h.call("DELETE", "/api/v1/config/vpn/nope", nil, s, nil)
	if missingDelete.status != 200 || missingDelete.body["ok"] != true {
		t.Fatalf("delete missing vpn config = %d %s", missingDelete.status, missingDelete.rawBody)
	}
}

func TestVPNConfigConnectValidationAndSidecarProviders(t *testing.T) {
	var sidecarStatus atomic.Value
	sidecarStatus.Store("stopped")
	var sidecarConnection map[string]any
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "sidecar-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/conf":
			_, _ = w.Write([]byte(`{"configs":[{"name":"Work","type":"wireguard"}]}`))
		case "/v1/vpn/connection":
			if r.Method == http.MethodPost {
				_ = json.NewDecoder(r.Body).Decode(&sidecarConnection)
				sidecarStatus.Store("running")
			} else if r.Method == http.MethodDelete {
				sidecarStatus.Store("stopped")
			}
			_, _ = w.Write([]byte(`{}`))
		case "/v1/vpn/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": sidecarStatus.Load().(string)})
		case "/v1/publicip/ip":
			_, _ = w.Write([]byte(`{"public_ip":"198.51.100.9"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer sidecar.Close()

	env := map[string]string{
		"WHYDAH_EMBEDDED_ENGINES":  "1",
		"WHYDAH_VPN_EMBEDDED":      "1",
		"WHYDAH_VPN_CONTROL_URL":   "http://127.0.0.1:1",
		"WHYDAH_VPN_CONTROL_TOKEN": "unused",
		"WHYDAH_VPN_SIDECAR_URL":   sidecar.URL,
		"WHYDAH_VPN_SIDECAR_KEY":   "sidecar-secret",
	}
	h := newHarnessWithEnv(t, nil, env)
	s := h.setupAdmin()
	ctx := context.Background()

	saved := h.call("POST", "/api/v1/config/vpn", map[string]any{
		"provider": "wireguard", "scope": "usenet",
	}, s, nil)
	if saved.status != 200 {
		t.Fatalf("save wireguard config = %d %s", saved.status, saved.rawBody)
	}
	if _, err := h.raw.Exec(ctx, `UPDATE vpn_configs SET enabled = 1`); err != nil {
		t.Fatal(err)
	}
	servers := h.call("GET", "/api/v1/vpn/servers", nil, s, nil)
	serverRows, _ := servers.body2()
	if servers.status != 200 || len(serverRows) != 1 || serverRows[0].(map[string]any)["id"] != "Work" {
		t.Fatalf("wireguard sidecar servers = %d %s", servers.status, servers.rawBody)
	}
	connect := h.call("POST", "/api/v1/vpn/connect", map[string]any{"serverId": "Work"}, s, nil)
	if connect.status != 200 || connect.body["state"] != "connected" || connect.body["provider"] != "wireguard" ||
		connect.body["publicIp"] != "198.51.100.9" || connect.body["portForward"] != nil {
		t.Fatalf("wireguard connect = %d %s", connect.status, connect.rawBody)
	}
	if sidecarConnection["vpn"] != "wireguard" || sidecarConnection["config"] != "Work" {
		t.Fatalf("wireguard connect body = %v", sidecarConnection)
	}
	if err := h.raw.QueryRow(ctx, `SELECT server FROM vpn_configs WHERE id = ?`, saved.body["id"]).Scan(new(string)); err != nil {
		// Stored server is the server id, then the public IP after status poll
		// updates it; both are strings, so just check it is non-empty.
		t.Fatalf("read wireguard server: %v", err)
	}
	var storedServer string
	if err := h.raw.QueryRow(ctx, `SELECT server FROM vpn_configs WHERE id = ?`, saved.body["id"]).Scan(&storedServer); err != nil || storedServer == "" {
		t.Fatalf("wireguard stored server = %q err=%v", storedServer, err)
	}
	disconnect := h.call("POST", "/api/v1/vpn/disconnect", nil, s, nil)
	if disconnect.status != 200 || disconnect.body["state"] != "disconnected" {
		t.Fatalf("wireguard disconnect = %d %s", disconnect.status, disconnect.rawBody)
	}
	// Sidecar provider is not a config connector, so connect chooses the
	// server list and updates country/server.
	connectByCountry := h.call("POST", "/api/v1/vpn/connect", map[string]any{"country": "nowhere"}, s, nil)
	if connectByCountry.status != 200 || connectByCountry.body["state"] != "connected" {
		t.Fatalf("wireguard connect fallback server = %d %s", connectByCountry.status, connectByCountry.rawBody)
	}
	var storedCountry string
	if err := h.raw.QueryRow(ctx, `SELECT country FROM vpn_configs WHERE id = ?`, saved.body["id"]).Scan(&storedCountry); err != nil || storedCountry != "" {
		t.Fatalf("wireguard stored country = %q err=%v", storedCountry, err)
	}
}
