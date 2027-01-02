package server_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type oidcTestProvider struct {
	mu           sync.Mutex
	key          *rsa.PrivateKey
	issuer       string
	claims       map[string]any
	tokenStatus  int
	calls        []url.Values
	redirectFrom map[string]string
}

func signJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": "k1"})
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	headerPart := base64.RawURLEncoding.EncodeToString(header)
	payloadPart := base64.RawURLEncoding.EncodeToString(payload)
	signingInput := headerPart + "." + payloadPart
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func newOIDCTestProvider(t *testing.T) *oidcTestProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	provider := &oidcTestProvider{key: key, tokenStatus: 200, claims: map[string]any{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider.mu.Lock()
		defer provider.mu.Unlock()
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			w.Header().Set("content-type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 provider.issuer,
				"authorization_endpoint": provider.issuer + "/authorize",
				"token_endpoint":         provider.issuer + "/token",
				"jwks_uri":               provider.issuer + "/jwks",
			})
		case "/jwks":
			w.Header().Set("content-type", "application/json")
			n := base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes())
			e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes())
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{
				map[string]any{"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig", "n": n, "e": e},
			}})
		case "/token":
			if err := r.ParseForm(); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			copied := url.Values{}
			for key, values := range r.Form {
				copied[key] = append([]string{}, values...)
			}
			provider.calls = append(provider.calls, copied)
			if provider.tokenStatus != 200 {
				w.WriteHeader(provider.tokenStatus)
				return
			}
			token := signJWT(t, key, provider.claims)
			w.Header().Set("content-type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id_token": token, "token_type": "Bearer"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	// Set the issuer before any request is made.
	provider.issuer = server.URL
	// httptest.NewServer captured provider.issuer on request; since the handler
	// closes over the provider pointer the assigned URL is visible.
	return provider
}

func oidcCookieValue(headers []*http.Cookie, name string) string {
	for _, cookie := range headers {
		if cookie.Name == name && cookie.Value != "" {
			return cookie.Value
		}
	}
	return ""
}

func TestOIDCFlowAndAccountProvisioning(t *testing.T) {
	provider := newOIDCTestProvider(t)
	t.Setenv("WHYDAH_OIDC_ISSUER", provider.issuer+"/")
	t.Setenv("WHYDAH_OIDC_CLIENT_ID", "client-1")
	t.Setenv("WHYDAH_OIDC_CLIENT_SECRET", "secret-1")
	t.Setenv("WHYDAH_OIDC_LABEL", "Corp SSO")
	t.Setenv("WHYDAH_OIDC_ADMIN_GROUP", "admins")
	t.Setenv("WHYDAH_OIDC_DEFAULT_ROLE", "user")

	h := newHarness(t)
	h.setupAdmin()
	ctx := context.Background()

	status := h.do("GET", "/api/v1/auth/status", nil, nil)
	if status.status != 200 || status.body["oidcEnabled"] != true || status.body["oidcLabel"] != "Corp SSO" {
		t.Fatalf("auth status oidc = %d %s", status.status, status.rawBody)
	}

	forwarded := map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "auth.example.com"}
	login := h.do("GET", "/api/v1/auth/oidc/login", nil, forwarded)
	if login.status != http.StatusFound {
		t.Fatalf("oidc login = %d %s", login.status, login.rawBody)
	}
	location, err := url.Parse(login.header.Get("Location"))
	if err != nil {
		t.Fatalf("login location = %q: %v", login.header.Get("Location"), err)
	}
	if location.String()[:len(provider.issuer+"/authorize")] != provider.issuer+"/authorize" {
		t.Fatalf("authorize endpoint = %s", location.String())
	}
	query := location.Query()
	if query.Get("client_id") != "client-1" || query.Get("response_type") != "code" ||
		query.Get("redirect_uri") != "https://auth.example.com/api/v1/auth/oidc/callback" ||
		query.Get("scope") != "openid profile email" || query.Get("state") == "" ||
		query.Get("code_challenge") == "" || query.Get("code_challenge_method") != "S256" {
		t.Fatalf("authorize query = %v", query)
	}
	state := query.Get("state")
	stateCookie := oidcCookieValue(login.cookies, "whydah-oidc-state")
	verifier := oidcCookieValue(login.cookies, "whydah-oidc-verifier")
	if stateCookie != state || verifier == "" {
		t.Fatalf("oidc cookies state=%q verifier=%q want state %q", stateCookie, verifier, state)
	}
	for _, cookie := range login.cookies {
		if cookie.Name == "whydah-oidc-state" || cookie.Name == "whydah-oidc-verifier" {
			if cookie.Path != "/api/v1/auth/oidc" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode ||
				cookie.MaxAge != 600 || !cookie.Secure {
				t.Fatalf("oidc cookie %s = %+v", cookie.Name, cookie)
			}
		}
	}

	// Error query redirects back with oidc_error.
	errRes := h.do("GET", "/api/v1/auth/oidc/callback?error=access_denied", nil, nil)
	if errRes.status != http.StatusFound || errRes.header.Get("Location") != "/?oidc_error=access_denied" {
		t.Fatalf("callback provider error = %d %q %s", errRes.status, errRes.header.Get("Location"), errRes.rawBody)
	}
	descRes := h.do("GET", "/api/v1/auth/oidc/callback?error=access_denied&error_description=User%20denied", nil, nil)
	if descRes.status != http.StatusFound || descRes.header.Get("Location") != "/?oidc_error=User%20denied" {
		t.Fatalf("callback error description = %d %q", descRes.status, descRes.header.Get("Location"))
	}

	// State mismatch is rejected before token exchange.
	cookieHeader := "whydah-oidc-state=other; whydah-oidc-verifier=" + verifier
	mismatch := h.do("GET", "/api/v1/auth/oidc/callback?code=good-code&state="+url.QueryEscape(state), nil,
		map[string]string{"Cookie": cookieHeader})
	if mismatch.status != http.StatusFound || mismatch.header.Get("Location") != "/?oidc_error=Invalid%20or%20expired%20sign-in%20response" {
		t.Fatalf("callback state mismatch = %d %q", mismatch.status, mismatch.header.Get("Location"))
	}
	provider.mu.Lock()
	callsAfterMismatch := len(provider.calls)
	provider.mu.Unlock()
	if callsAfterMismatch != 0 {
		t.Fatalf("token endpoint called on state mismatch: %d", callsAfterMismatch)
	}

	// Successful callback creates an admin from the admin group.
	provider.mu.Lock()
	provider.claims = map[string]any{
		"iss": provider.issuer, "aud": "client-1", "sub": "sub-1", "exp": time.Now().Add(time.Hour).Unix(),
		"preferred_username": "Alice.Admin!", "email": "alice@example.com", "groups": []any{"users", "admins"},
	}
	provider.mu.Unlock()
	callbackHeaders := map[string]string{
		"Cookie":            "whydah-oidc-state=" + state + "; whydah-oidc-verifier=" + verifier,
		"X-Forwarded-Proto": "https",
		"X-Forwarded-Host":  "auth.example.com",
	}
	callback := h.do("GET", "/api/v1/auth/oidc/callback?code=good-code&state="+url.QueryEscape(state), nil, callbackHeaders)
	if callback.status != http.StatusFound || callback.header.Get("Location") != "/" {
		t.Fatalf("callback = %d %q %s", callback.status, callback.header.Get("Location"), callback.rawBody)
	}
	provider.mu.Lock()
	if len(provider.calls) != 1 {
		provider.mu.Unlock()
		t.Fatalf("token calls = %d", len(provider.calls))
	}
	tokenForm := provider.calls[0]
	provider.mu.Unlock()
	if tokenForm.Get("grant_type") != "authorization_code" || tokenForm.Get("code") != "good-code" ||
		tokenForm.Get("redirect_uri") != "https://auth.example.com/api/v1/auth/oidc/callback" ||
		tokenForm.Get("client_id") != "client-1" || tokenForm.Get("client_secret") != "secret-1" ||
		tokenForm.Get("code_verifier") != verifier {
		t.Fatalf("token form = %v", tokenForm)
	}
	sessionCookie := oidcCookieValue(callback.cookies, "whydah_session")
	if sessionCookie == "" {
		t.Fatalf("callback did not set session cookie: %s", callback.rawBody)
	}
	for _, cookie := range callback.cookies {
		if cookie.Name == "whydah_session" && cookie.MaxAge != 10080*60 {
			t.Fatalf("session cookie maxAge = %d", cookie.MaxAge)
		}
		if (cookie.Name == "whydah-oidc-state" || cookie.Name == "whydah-oidc-verifier") && cookie.MaxAge >= 0 {
			t.Fatalf("oidc cookie not cleared: %+v", cookie)
		}
	}
	var userID, username, role, scope string
	var disabled int
	if err := h.raw.QueryRow(ctx, `SELECT id, username, role, access_scope, disabled FROM users WHERE username = 'Alice.Admin'`).
		Scan(&userID, &username, &role, &scope, &disabled); err != nil {
		t.Fatalf("read oidc created user: %v", err)
	}
	if role != "admin" || scope != "full" || disabled != 0 {
		t.Fatalf("oidc created user = %s %s %s %d", username, role, scope, disabled)
	}
	var identityIssuer, identitySubject, identityEmail string
	if err := h.raw.QueryRow(ctx, `SELECT issuer, subject, email FROM oidc_identities WHERE user_id = ?`, userID).
		Scan(&identityIssuer, &identitySubject, &identityEmail); err != nil {
		t.Fatalf("read oidc identity: %v", err)
	}
	if identityIssuer != provider.issuer || identitySubject != "sub-1" || identityEmail != "alice@example.com" {
		t.Fatalf("oidc identity = %s %s %s", identityIssuer, identitySubject, identityEmail)
	}
	var auditTarget, auditDetail string
	if err := h.raw.QueryRow(ctx, `SELECT target, detail FROM audit_log WHERE action = 'auth.oidc.created'`).Scan(&auditTarget, &auditDetail); err != nil ||
		auditTarget != "Alice.Admin" || !strings.Contains(auditDetail, provider.issuer) {
		t.Fatalf("oidc create audit = %q %q err=%v", auditTarget, auditDetail, err)
	}
	// Session authenticates as the created user.
	me := h.do("GET", "/api/v1/auth/me", nil, map[string]string{"Cookie": "whydah_session=" + sessionCookie})
	if me.status != 200 || me.body["username"] != "Alice.Admin" || me.body["role"] != "admin" || me.body["accessScope"] != "full" {
		t.Fatalf("oidc session me = %d %s", me.status, me.rawBody)
	}

	// Second sign-in for the same subject reuses the identity.
	secondLogin := h.do("GET", "/api/v1/auth/oidc/login", nil, forwarded)
	secondLocation, _ := url.Parse(secondLogin.header.Get("Location"))
	secondState := secondLocation.Query().Get("state")
	secondVerifier := oidcCookieValue(secondLogin.cookies, "whydah-oidc-verifier")
	provider.mu.Lock()
	provider.claims["email"] = "alice-new@example.com"
	provider.claims["preferred_username"] = "ignored"
	provider.mu.Unlock()
	secondCallback := h.do("GET", "/api/v1/auth/oidc/callback?code=second-code&state="+url.QueryEscape(secondState), nil, map[string]string{
		"Cookie":            "whydah-oidc-state=" + secondState + "; whydah-oidc-verifier=" + secondVerifier,
		"X-Forwarded-Proto": "https",
		"X-Forwarded-Host":  "auth.example.com",
	})
	if secondCallback.status != http.StatusFound || secondCallback.header.Get("Location") != "/" {
		t.Fatalf("second callback = %d %q %s", secondCallback.status, secondCallback.header.Get("Location"), secondCallback.rawBody)
	}
	var userCount, identityCount, createAuditCount int
	_ = h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&userCount)
	_ = h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM oidc_identities`).Scan(&identityCount)
	_ = h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM audit_log WHERE action = 'auth.oidc.created'`).Scan(&createAuditCount)
	if userCount != 2 || identityCount != 1 || createAuditCount != 1 {
		t.Fatalf("second sign-in counts users=%d identities=%d audit=%d", userCount, identityCount, createAuditCount)
	}
	if err := h.raw.QueryRow(ctx, `SELECT email FROM oidc_identities WHERE subject = 'sub-1'`).Scan(&identityEmail); err != nil ||
		identityEmail != "alice-new@example.com" {
		t.Fatalf("updated oidc email = %q err=%v", identityEmail, err)
	}

	// Non-admin default role and limited scope.
	thirdLogin := h.do("GET", "/api/v1/auth/oidc/login", nil, forwarded)
	thirdLocation, _ := url.Parse(thirdLogin.header.Get("Location"))
	thirdState := thirdLocation.Query().Get("state")
	thirdVerifier := oidcCookieValue(thirdLogin.cookies, "whydah-oidc-verifier")
	provider.mu.Lock()
	provider.claims = map[string]any{
		"iss": provider.issuer, "aud": "client-1", "sub": "sub-2", "exp": time.Now().Add(time.Hour).Unix(),
		"name": "Bob User", "groups": "users",
	}
	provider.mu.Unlock()
	thirdCallback := h.do("GET", "/api/v1/auth/oidc/callback?code=third-code&state="+url.QueryEscape(thirdState), nil, map[string]string{
		"Cookie":            "whydah-oidc-state=" + thirdState + "; whydah-oidc-verifier=" + thirdVerifier,
		"X-Forwarded-Proto": "https",
		"X-Forwarded-Host":  "auth.example.com",
	})
	if thirdCallback.status != http.StatusFound || thirdCallback.header.Get("Location") != "/" {
		t.Fatalf("third callback = %d %q", thirdCallback.status, thirdCallback.header.Get("Location"))
	}
	var bobRole, bobScope string
	if err := h.raw.QueryRow(ctx, `SELECT role, access_scope FROM users WHERE username = 'BobUser'`).Scan(&bobRole, &bobScope); err != nil ||
		bobRole != "user" || bobScope != "limited" {
		t.Fatalf("bob user = %s %s err=%v", bobRole, bobScope, err)
	}

	// Token endpoint failures and claim validation failures redirect with an error.
	provider.mu.Lock()
	provider.tokenStatus = 500
	provider.mu.Unlock()
	tokenFailureLocation := failLoginFor(t, h, provider, forwarded, "bad-code")
	if tokenFailureLocation != "/?oidc_error=OIDC%20token%20exchange%20failed%20(500)" {
		t.Fatalf("token failure location = %q", tokenFailureLocation)
	}
	provider.mu.Lock()
	provider.tokenStatus = 200
	provider.mu.Unlock()
	badAudience := map[string]any{
		"iss": provider.issuer, "aud": "other-client", "sub": "sub-bad", "exp": time.Now().Add(time.Hour).Unix(),
	}
	if location := failLoginWithClaims(t, h, provider, forwarded, badAudience); !strings.Contains(location, "aud") {
		t.Fatalf("bad audience location = %q", location)
	}
	expired := map[string]any{
		"iss": provider.issuer, "aud": "client-1", "sub": "sub-expired", "exp": time.Now().Add(-time.Hour).Unix(),
	}
	if location := failLoginWithClaims(t, h, provider, forwarded, expired); !strings.Contains(location, "expired") {
		t.Fatalf("expired location = %q", location)
	}
	noSub := map[string]any{"iss": provider.issuer, "aud": "client-1", "exp": time.Now().Add(time.Hour).Unix()}
	if location := failLoginWithClaims(t, h, provider, forwarded, noSub); !strings.Contains(location, "no%20subject") {
		t.Fatalf("no subject location = %q", location)
	}
	var finalUserCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&finalUserCount); err != nil || finalUserCount != 3 {
		t.Fatalf("user count after failures = %d err=%v", finalUserCount, err)
	}
}

func failLoginFor(t *testing.T, h *testHarness, provider *oidcTestProvider, forwarded map[string]string, code string) string {
	t.Helper()
	login := h.do("GET", "/api/v1/auth/oidc/login", nil, forwarded)
	loc, _ := url.Parse(login.header.Get("Location"))
	state := loc.Query().Get("state")
	verifier := oidcCookieValue(login.cookies, "whydah-oidc-verifier")
	res := h.do("GET", "/api/v1/auth/oidc/callback?code="+code+"&state="+url.QueryEscape(state), nil, map[string]string{
		"Cookie":            "whydah-oidc-state=" + state + "; whydah-oidc-verifier=" + verifier,
		"X-Forwarded-Proto": "https",
		"X-Forwarded-Host":  "auth.example.com",
	})
	return res.header.Get("Location")
}

func failLoginWithClaims(t *testing.T, h *testHarness, provider *oidcTestProvider, forwarded map[string]string, claims map[string]any) string {
	t.Helper()
	provider.mu.Lock()
	provider.claims = claims
	provider.tokenStatus = 200
	provider.mu.Unlock()
	return failLoginFor(t, h, provider, forwarded, "bad-code")
}

func TestOIDCDisabledAndRedirectOverride(t *testing.T) {
	t.Setenv("WHYDAH_OIDC_ISSUER", "")
	t.Setenv("WHYDAH_OIDC_CLIENT_ID", "")
	t.Setenv("WHYDAH_OIDC_CLIENT_SECRET", "")
	h := newHarness(t)
	status := h.do("GET", "/api/v1/auth/status", nil, nil)
	if status.status != 200 || status.body["oidcEnabled"] != false {
		t.Fatalf("disabled oidc status = %d %s", status.status, status.rawBody)
	}
	if _, present := status.body["oidcLabel"]; present {
		t.Fatalf("disabled oidc should omit label: %s", status.rawBody)
	}
	login := h.do("GET", "/api/v1/auth/oidc/login", nil, nil)
	if login.status != 404 || errCode(login.body) != "oidc_disabled" || errMessage(login.body) != "OIDC is not configured" {
		t.Fatalf("disabled oidc login = %d %s", login.status, login.rawBody)
	}
	callback := h.do("GET", "/api/v1/auth/oidc/callback", nil, nil)
	if callback.status != http.StatusFound || callback.header.Get("Location") != "/?oidc_error=OIDC+is+not+configured" {
		t.Fatalf("disabled oidc callback = %d %q", callback.status, callback.header.Get("Location"))
	}

	// Redirect URL override and default role readonly.
	provider := newOIDCTestProvider(t)
	t.Setenv("WHYDAH_OIDC_ISSUER", provider.issuer)
	t.Setenv("WHYDAH_OIDC_CLIENT_ID", "client-2")
	t.Setenv("WHYDAH_OIDC_CLIENT_SECRET", "secret-2")
	t.Setenv("WHYDAH_OIDC_REDIRECT_URL", "https://override.example/cb")
	t.Setenv("WHYDAH_OIDC_DEFAULT_ROLE", "readonly")
	t.Setenv("WHYDAH_OIDC_ADMIN_GROUP", "")
	h2 := newHarness(t)
	login2 := h2.do("GET", "/api/v1/auth/oidc/login", nil, nil)
	loc, _ := url.Parse(login2.header.Get("Location"))
	if login2.status != http.StatusFound || loc.Query().Get("redirect_uri") != "https://override.example/cb" {
		t.Fatalf("override login = %d %v", login2.status, loc)
	}
	for _, cookie := range login2.cookies {
		if cookie.Name == "whydah-oidc-state" && cookie.Secure {
			t.Fatalf("state cookie should not be secure without forwarded https: %+v", cookie)
		}
	}
	state := loc.Query().Get("state")
	verifier := oidcCookieValue(login2.cookies, "whydah-oidc-verifier")
	provider.mu.Lock()
	provider.claims = map[string]any{
		"iss": provider.issuer, "aud": "client-2", "sub": "sub-ro", "exp": time.Now().Add(time.Hour).Unix(),
		"preferred_username": "Read Only", "groups": []any{"admins"},
	}
	provider.mu.Unlock()
	callback2 := h2.do("GET", "/api/v1/auth/oidc/callback?code=code&state="+url.QueryEscape(state), nil, map[string]string{
		"Cookie": "whydah-oidc-state=" + state + "; whydah-oidc-verifier=" + verifier,
	})
	if callback2.status != http.StatusFound || callback2.header.Get("Location") != "/" {
		t.Fatalf("readonly callback = %d %q %s", callback2.status, callback2.header.Get("Location"), callback2.rawBody)
	}
	var role, scope string
	if err := h2.raw.QueryRow(context.Background(), `SELECT role, access_scope FROM users WHERE username = 'ReadOnly'`).Scan(&role, &scope); err != nil ||
		role != "readonly" || scope != "limited" {
		t.Fatalf("readonly user = %s %s err=%v", role, scope, err)
	}
	provider.mu.Lock()
	if len(provider.calls) == 0 || provider.calls[len(provider.calls)-1].Get("client_id") != "client-2" {
		provider.mu.Unlock()
		t.Fatal("token exchange client mismatch")
	}
	provider.mu.Unlock()
	_ = fmt.Sprint
	_ = json.Marshal
	_ = strings.TrimSpace
}
