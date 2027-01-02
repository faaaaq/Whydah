package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/artwork"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/config"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/modules"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/server"
	"github.com/faaaaq/whydah/internal/settings"
	"github.com/faaaaq/whydah/internal/subsonic"
	"github.com/faaaaq/whydah/internal/testutil"
)

type testHarness struct {
	t           *testing.T
	handler     http.Handler
	srv         *server.Server
	auth        *auth.Service
	raw         *db.Raw
	secrets     *secretbox.Box
	subsonicSvc *subsonic.Service
	metadataSvc *metadata.Service
	configDir   string
}

func newHarness(t *testing.T) *testHarness {
	t.Helper()
	return newHarnessWithOverrides(t, map[string]bool{"music": true, "music-server": true})
}

func newHarnessWithOverrides(t *testing.T, overrides map[string]bool) *testHarness {
	t.Helper()
	return newHarnessWithEnv(t, overrides, nil)
}

func newHarnessWithEnv(t *testing.T, overrides map[string]bool, env map[string]string) *testHarness {
	t.Helper()
	raw := testutil.MigratedSQLite(t)
	if err := catalog.SeedDefaults(context.Background(), raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatalf("seed defaults: %v", err)
	}
	configDir := t.TempDir()
	cfg := config.Config{
		DB:            config.DB{Driver: config.DBDriverSQLite},
		ConfigDir:     configDir,
		StorageDir:    env["WHYDAH_STORAGE_DIR"],
		VPNIsolated:   env["WHYDAH_VPN_ISOLATED"] == "1" || env["WHYDAH_VPN_ISOLATED"] == "true",
		VPNEmbedded:   env["WHYDAH_VPN_EMBEDDED"] == "1",
		VPNSidecarURL: env["WHYDAH_VPN_SIDECAR_URL"],
		VPNSidecarKey: env["WHYDAH_VPN_SIDECAR_KEY"],
		VPNControlURL: env["WHYDAH_VPN_CONTROL_URL"],
		VPNControlKey: env["WHYDAH_VPN_CONTROL_TOKEN"],
	}
	secrets, err := secretbox.FromEnvOrFile(configDir, "")
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	store := settings.NewStore(raw)
	initial, err := store.Load(context.Background(), true)
	if err != nil {
		t.Fatalf("settings load: %v", err)
	}
	authSvc := auth.NewService(raw, auth.Options{
		SessionIdleMinutes:  initial.Auth.SessionIdleMinutes,
		SessionAbsoluteDays: initial.Auth.SessionAbsoluteDays,
	})
	registry := modules.Resolve(modules.ResolutionInput{
		Available: modules.Availability(env),
		Overrides: overrides,
	})
	subsonicSvc := subsonic.NewService(raw, secrets)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	metadataRegistry := providers.NewRegistry[metadata.Provider]("metadata", "1", logger)
	metadataSvc := metadata.NewService(metadata.Options{DB: raw, Registry: metadataRegistry, Logger: logger})
	if err := metadataSvc.ConfigureProviders(context.Background(), secrets); err != nil {
		t.Fatalf("configure metadata providers: %v", err)
	}
	srv := server.New(server.Options{
		Config:   cfg,
		DB:       raw,
		Auth:     authSvc,
		Settings: store,
		Modules:  registry,
		Logger:   logger,
		Subsonic: subsonicSvc,
		Secrets:  secrets,
		Artwork:  artwork.NewService(raw, configDir, logger),
		Metadata: metadataSvc,
	})
	return &testHarness{t: t, handler: srv.Handler(), srv: srv, auth: authSvc, raw: raw, secrets: secrets, subsonicSvc: subsonicSvc, metadataSvc: metadataSvc, configDir: configDir}
}

type response struct {
	status  int
	body    map[string]any
	rawBody []byte
	header  http.Header
	cookies []*http.Cookie
}

func (h *testHarness) do(method, path string, payload any, headers map[string]string) response {
	h.t.Helper()
	var body io.Reader
	if payload != nil {
		switch value := payload.(type) {
		case string:
			body = strings.NewReader(value)
		default:
			encoded, err := json.Marshal(payload)
			if err != nil {
				h.t.Fatalf("marshal payload: %v", err)
			}
			body = bytes.NewReader(encoded)
		}
	}
	req := httptest.NewRequest(method, path, body)
	if payload != nil {
		if _, ok := headers["Content-Type"]; !ok {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	res := rec.Result()
	raw, _ := io.ReadAll(res.Body)
	out := response{status: res.StatusCode, rawBody: raw, header: res.Header, cookies: res.Cookies()}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "application/json") && len(raw) > 0 {
		_ = json.Unmarshal(raw, &out.body)
	}
	return out
}

type session struct {
	cookie string
	csrf   string
}

func (h *testHarness) setupAdmin() session {
	h.t.Helper()
	res := h.do("POST", "/api/v1/auth/setup", map[string]any{"username": "admin", "password": "adminadmin"}, nil)
	if res.status != 200 {
		h.t.Fatalf("setup status = %d body=%s", res.status, res.rawBody)
	}
	var cookie string
	for _, c := range res.cookies {
		if c.Name == server.SessionCookie {
			cookie = c.Name + "=" + c.Value
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != 604800 {
				h.t.Fatalf("unexpected session cookie: %+v", c)
			}
		}
	}
	if cookie == "" {
		h.t.Fatal("setup did not set session cookie")
	}
	csrf, _ := res.body["csrfToken"].(string)
	if csrf == "" {
		h.t.Fatal("setup did not return csrfToken")
	}
	return session{cookie: cookie, csrf: csrf}
}

func (h *testHarness) call(method, path string, payload any, s session, extra map[string]string) response {
	h.t.Helper()
	headers := map[string]string{}
	if s.cookie != "" {
		headers["Cookie"] = s.cookie
	}
	if s.csrf != "" {
		headers["x-whydah-csrf"] = s.csrf
	}
	for key, value := range extra {
		headers[key] = value
	}
	return h.do(method, path, payload, headers)
}

func TestAuthStatusAndUnauthenticated(t *testing.T) {
	h := newHarness(t)
	status := h.do("GET", "/api/v1/auth/status", nil, nil)
	if status.status != 200 || status.body["firstRun"] != true || status.body["authenticated"] != false || status.body["user"] != nil {
		t.Fatalf("status = %d %s", status.status, status.rawBody)
	}
	if _, present := status.body["csrfToken"]; present {
		t.Fatalf("unauthenticated status included csrfToken: %s", status.rawBody)
	}
	denied := h.do("GET", "/api/v1/library", nil, nil)
	if denied.status != 401 {
		t.Fatalf("library status = %d", denied.status)
	}
	if code := errCode(denied.body); code != "unauthorized" {
		t.Fatalf("error code = %q body=%s", code, denied.rawBody)
	}
	health := h.do("GET", "/api/v1/health", nil, nil)
	if health.status != 200 || health.body["ok"] != true {
		t.Fatalf("health = %d %s", health.status, health.rawBody)
	}
	if health.header.Get("x-content-type-options") != "nosniff" || health.header.Get("x-frame-options") != "DENY" {
		t.Fatalf("missing security headers: %v", health.header)
	}
}

func TestSetupLoginSessionAndCSRF(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	status := h.call("GET", "/api/v1/auth/status", nil, s, nil)
	if status.body["firstRun"] != false || status.body["authenticated"] != true || status.body["csrfToken"] != s.csrf {
		t.Fatalf("status after setup = %s", status.rawBody)
	}
	user, _ := status.body["user"].(map[string]any)
	if user == nil || user["username"] != "admin" || user["role"] != "admin" || user["accessScope"] != "full" {
		t.Fatalf("status user = %s", status.rawBody)
	}
	secondSetup := h.do("POST", "/api/v1/auth/setup", map[string]any{"username": "other", "password": "password123"}, nil)
	if secondSetup.status != 403 || errCode(secondSetup.body) != "forbidden" {
		t.Fatalf("second setup = %d %s", secondSetup.status, secondSetup.rawBody)
	}
	modulesRes := h.call("GET", "/api/v1/auth/setup/modules", nil, s, nil)
	if modulesRes.status != 403 || errMessage(modulesRes.body) != "Setup has already been completed" {
		t.Fatalf("setup modules after setup = %d %s", modulesRes.status, modulesRes.rawBody)
	}

	missingCSRF := h.do("POST", "/api/v1/auth/apikey", nil, map[string]string{"Cookie": s.cookie})
	if missingCSRF.status != 403 || errCode(missingCSRF.body) != "csrf_failed" {
		t.Fatalf("missing csrf = %d %s", missingCSRF.status, missingCSRF.rawBody)
	}
	withCSRF := h.call("POST", "/api/v1/auth/apikey", nil, s, nil)
	if withCSRF.status != 200 || !strings.HasPrefix(withCSRF.body["key"].(string), "why_") {
		t.Fatalf("create apikey = %d %s", withCSRF.status, withCSRF.rawBody)
	}

	me := h.call("GET", "/api/v1/auth/me", nil, s, nil)
	if me.status != 200 || me.body["username"] != "admin" || me.body["role"] != "admin" {
		t.Fatalf("me = %d %s", me.status, me.rawBody)
	}
	logout := h.call("POST", "/api/v1/auth/logout", nil, s, nil)
	if logout.status != 200 || logout.body["ok"] != true {
		t.Fatalf("logout = %d %s", logout.status, logout.rawBody)
	}
	afterLogout := h.call("GET", "/api/v1/auth/me", nil, s, nil)
	if afterLogout.status != 401 || errMessage(afterLogout.body) != "Session expired" {
		t.Fatalf("me after logout = %d %s", afterLogout.status, afterLogout.rawBody)
	}
	badLogin := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "admin", "password": "wrong"}, nil)
	if badLogin.status != 401 || errMessage(badLogin.body) != "Invalid username or password" {
		t.Fatalf("bad login = %d %s", badLogin.status, badLogin.rawBody)
	}
	login := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "admin", "password": "adminadmin"}, nil)
	if login.status != 200 || login.body["sessionToken"] == "" || login.body["csrfToken"] == "" {
		t.Fatalf("login = %d %s", login.status, login.rawBody)
	}
	loginUser := login.body["user"].(map[string]any)
	if loginUser["username"] != "admin" || loginUser["invitePending"] != false || loginUser["inviteExpiresAt"] != nil {
		t.Fatalf("login user = %s", login.rawBody)
	}
}

func TestSetupModulesAndValidation(t *testing.T) {
	h := newHarness(t)
	mods := h.do("GET", "/api/v1/auth/setup/modules", nil, nil)
	if mods.status != 200 {
		t.Fatalf("setup modules = %d %s", mods.status, mods.rawBody)
	}
	list, _ := mods.body["modules"].([]any)
	if len(list) == 0 {
		t.Fatalf("no modules: %s", mods.rawBody)
	}
	core := list[0].(map[string]any)
	if core["id"] != "core" || core["selectable"] != false || core["lockReason"] != "Always on" {
		t.Fatalf("core module = %v", core)
	}
	unknown := h.do("POST", "/api/v1/auth/setup", map[string]any{"username": "admin", "password": "adminadmin", "modules": map[string]any{"nope": true}}, nil)
	if unknown.status != 400 || errCode(unknown.body) != "bad_request" || errMessage(unknown.body) != "Unknown module: nope" {
		t.Fatalf("unknown module = %d %s", unknown.status, unknown.rawBody)
	}
	badDep := h.do("POST", "/api/v1/auth/setup", map[string]any{"username": "admin", "password": "adminadmin", "modules": map[string]any{"music-server": true, "music": false}}, nil)
	if badDep.status != 400 || errMessage(badDep.body) != "Music server (Subsonic) requires Music" {
		t.Fatalf("bad dependency = %d %s", badDep.status, badDep.rawBody)
	}
	badType := h.do("POST", "/api/v1/auth/setup", map[string]any{"username": "admin", "password": "adminadmin", "modules": map[string]any{"music": "yes"}}, nil)
	if badType.status != 400 || errCode(badType.body) != "validation_error" {
		t.Fatalf("bad module type = %d %s", badType.status, badType.rawBody)
	}
	weak := h.do("POST", "/api/v1/auth/setup", map[string]any{"username": "admin", "password": "short"}, nil)
	if weak.status != 400 || errCode(weak.body) != "validation_error" {
		t.Fatalf("weak setup = %d %s", weak.status, weak.rawBody)
	}
	ok := h.do("POST", "/api/v1/auth/setup", map[string]any{"username": "admin", "password": "adminadmin", "modules": map[string]any{"subtitles": true}}, nil)
	if ok.status != 200 {
		t.Fatalf("setup with modules = %d %s", ok.status, ok.rawBody)
	}
}

func TestAPIKeyAndRBAC(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	created := h.call("POST", "/api/v1/users", map[string]any{"username": "reader", "password": "password123", "role": "readonly"}, s, nil)
	if created.status != 200 {
		t.Fatalf("create reader = %d %s", created.status, created.rawBody)
	}
	if created.body["accessScope"] != "limited" {
		t.Fatalf("reader default scope = %v", created.body["accessScope"])
	}
	bad := h.call("POST", "/api/v1/users", map[string]any{"username": "x", "password": "password123", "role": "boss"}, s, nil)
	if bad.status != 400 || errCode(bad.body) != "validation_error" {
		t.Fatalf("bad role = %d %s", bad.status, bad.rawBody)
	}
	readerLogin := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "reader", "password": "password123"}, nil)
	readerCSRF := readerLogin.body["csrfToken"].(string)
	var readerCookie string
	for _, c := range readerLogin.cookies {
		if c.Name == server.SessionCookie {
			readerCookie = c.Name + "=" + c.Value
		}
	}
	reader := session{cookie: readerCookie, csrf: readerCSRF}
	if res := h.call("GET", "/api/v1/users", nil, reader, nil); res.status != 403 || errMessage(res.body) != "This area is not available for your account" {
		t.Fatalf("limited user list users = %d %s", res.status, res.rawBody)
	}
	if res := h.call("GET", "/api/v1/auth/me", nil, reader, nil); res.status != 200 {
		t.Fatalf("limited user me = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/something", map[string]any{}, reader, nil); res.status != 403 || errMessage(res.body) != "Your account is read-only" {
		t.Fatalf("readonly mutation = %d %s", res.status, res.rawBody)
	}

	keyRes := h.call("POST", "/api/v1/auth/apikey", nil, s, nil)
	key := keyRes.body["key"].(string)
	apiList := h.do("GET", "/api/v1/users", nil, map[string]string{"x-api-key": key})
	if apiList.status != 200 {
		t.Fatalf("apikey users = %d %s", apiList.status, apiList.rawBody)
	}
	apiPost := h.do("POST", "/api/v1/users", map[string]any{"username": "bob", "password": "password123", "role": "user"}, map[string]string{"x-api-key": key})
	if apiPost.status != 200 {
		t.Fatalf("apikey create user = %d %s", apiPost.status, apiPost.rawBody)
	}
	if res := h.do("GET", "/api/v1/users", nil, map[string]string{"x-api-key": "wrong"}); res.status != 401 {
		t.Fatalf("invalid api key = %d %s", res.status, res.rawBody)
	}
	authBearer := h.do("GET", "/api/v1/auth/me", nil, map[string]string{"Authorization": "ApiKey " + key})
	if authBearer.status != 200 || authBearer.body["username"] != "admin" {
		t.Fatalf("authorization ApiKey = %d %s", authBearer.status, authBearer.rawBody)
	}
	revoke := h.call("DELETE", "/api/v1/auth/apikey", nil, s, nil)
	if revoke.status != 200 {
		t.Fatalf("revoke = %d %s", revoke.status, revoke.rawBody)
	}
	if res := h.do("GET", "/api/v1/users", nil, map[string]string{"x-api-key": key}); res.status != 401 {
		t.Fatalf("revoked key = %d %s", res.status, res.rawBody)
	}
	// A full-scope non-admin user passes middleware but admin-only handlers forbid.
	full := h.call("POST", "/api/v1/users", map[string]any{"username": "full", "password": "password123", "role": "user", "accessScope": "full"}, s, nil)
	if full.status != 200 {
		t.Fatalf("create full user = %d %s", full.status, full.rawBody)
	}
	fullLogin := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "full", "password": "password123"}, nil)
	var fullCookie string
	for _, c := range fullLogin.cookies {
		if c.Name == server.SessionCookie {
			fullCookie = c.Name + "=" + c.Value
		}
	}
	fullSession := session{cookie: fullCookie, csrf: fullLogin.body["csrfToken"].(string)}
	if res := h.call("GET", "/api/v1/users", nil, fullSession, nil); res.status != 403 || errMessage(res.body) != "Insufficient permissions" {
		t.Fatalf("full non-admin users = %d %s", res.status, res.rawBody)
	}
}

func TestInviteAndAuditAndPassword(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	invalidInvite := h.do("GET", "/api/v1/auth/invite/nope", nil, nil)
	if invalidInvite.status != 200 || invalidInvite.body["valid"] != false {
		t.Fatalf("invalid invite = %d %s", invalidInvite.status, invalidInvite.rawBody)
	}
	if _, present := invalidInvite.body["suggestedUsername"]; present {
		t.Fatalf("invalid invite included suggestedUsername: %s", invalidInvite.rawBody)
	}
	users := h.call("GET", "/api/v1/users", nil, s, nil)
	if users.status != 200 || !strings.HasPrefix(strings.TrimSpace(string(users.rawBody)), "[") {
		t.Fatalf("users response = %d %s", users.status, users.rawBody)
	}
	password := h.call("POST", "/api/v1/auth/password", map[string]any{"current": "adminadmin", "next": "newpassword1"}, s, nil)
	if password.status != 200 {
		t.Fatalf("password = %d %s", password.status, password.rawBody)
	}
	if after := h.call("GET", "/api/v1/auth/me", nil, s, nil); after.status != 401 {
		t.Fatalf("session survived password change: %d %s", after.status, after.rawBody)
	}
	relogin := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "admin", "password": "newpassword1"}, nil)
	if relogin.status != 200 {
		t.Fatalf("relogin = %d %s", relogin.status, relogin.rawBody)
	}
	var cookie string
	for _, c := range relogin.cookies {
		if c.Name == server.SessionCookie {
			cookie = c.Name + "=" + c.Value
		}
	}
	fresh := session{cookie: cookie, csrf: relogin.body["csrfToken"].(string)}
	audit := h.call("GET", "/api/v1/audit", nil, fresh, nil)
	if audit.status != 200 {
		t.Fatalf("audit = %d %s", audit.status, audit.rawBody)
	}
	var rows []map[string]any
	if err := json.Unmarshal(audit.rawBody, &rows); err != nil || len(rows) == 0 {
		t.Fatalf("audit rows = %v %s", err, audit.rawBody)
	}
	foundLogin := false
	for _, row := range rows {
		if row["action"] == "auth.login" {
			foundLogin = true
		}
	}
	if !foundLogin {
		t.Fatalf("audit missing auth.login: %s", audit.rawBody)
	}
}

func TestLoginRateLimit(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 20; i++ {
		res := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "missing", "password": "whatever"}, nil)
		if res.status == 429 {
			t.Fatalf("request %d rate limited too early", i+1)
		}
	}
	blocked := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "missing", "password": "whatever"}, nil)
	if blocked.status != 429 || errCode(blocked.body) != "rate_limited" {
		t.Fatalf("21st login attempt = %d %s", blocked.status, blocked.rawBody)
	}
	other := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"username":"missing","password":"whatever"}`))
	other.Header.Set("Content-Type", "application/json")
	other.Header.Set("X-Forwarded-For", "203.0.113.9, 10.0.0.1")
	other.RemoteAddr = "192.0.2.10:5555"
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, other)
	if rec.Code == 429 {
		t.Fatalf("different forwarded IP was rate limited: %d %s", rec.Code, rec.Body.String())
	}
}

func errCode(body map[string]any) string {
	errObj, _ := body["error"].(map[string]any)
	code, _ := errObj["code"].(string)
	return code
}

func errMessage(body map[string]any) string {
	errObj, _ := body["error"].(map[string]any)
	message, _ := errObj["message"].(string)
	return message
}
