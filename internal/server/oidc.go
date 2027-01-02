package server

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/ids"
)

type oidcConfig struct {
	Enabled      bool
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       string
	DefaultRole  auth.Role
	AdminGroup   string
	Label        *string
}

func oidcConfigFromEnv() oidcConfig {
	issuer := strings.TrimSpace(os.Getenv("WHYDAH_OIDC_ISSUER"))
	clientID := strings.TrimSpace(os.Getenv("WHYDAH_OIDC_CLIENT_ID"))
	clientSecret := strings.TrimSpace(os.Getenv("WHYDAH_OIDC_CLIENT_SECRET"))
	if issuer == "" || clientID == "" || clientSecret == "" {
		return oidcConfig{Enabled: false}
	}
	issuer = strings.TrimRight(issuer, "/")
	role := auth.RoleUser
	switch strings.TrimSpace(os.Getenv("WHYDAH_OIDC_DEFAULT_ROLE")) {
	case "admin":
		role = auth.RoleAdmin
	case "readonly":
		role = auth.RoleReadonly
	}
	scopes := strings.TrimSpace(os.Getenv("WHYDAH_OIDC_SCOPES"))
	if scopes == "" {
		scopes = "openid profile email"
	}
	label := strings.TrimSpace(os.Getenv("WHYDAH_OIDC_LABEL"))
	if label == "" {
		label = "Single sign-on"
	}
	return oidcConfig{
		Enabled: true, Issuer: issuer, ClientID: clientID, ClientSecret: clientSecret,
		RedirectURL: strings.TrimSpace(os.Getenv("WHYDAH_OIDC_REDIRECT_URL")),
		Scopes:      scopes, DefaultRole: role,
		AdminGroup: strings.TrimSpace(os.Getenv("WHYDAH_OIDC_ADMIN_GROUP")),
		Label:      &label,
	}
}

type oidcDiscoveryDoc struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JwksURI               string `json:"jwks_uri"`
	Issuer                string `json:"issuer"`
}

var (
	oidcDiscoveryMu    sync.Mutex
	oidcDiscoveryCache = map[string]oidcDiscoveryDoc{}
)

func oidcDiscovery(ctx context.Context, config oidcConfig) (oidcDiscoveryDoc, error) {
	oidcDiscoveryMu.Lock()
	cached, ok := oidcDiscoveryCache[config.Issuer]
	oidcDiscoveryMu.Unlock()
	if ok {
		return cached, nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, config.Issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return oidcDiscoveryDoc{}, err
	}
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return oidcDiscoveryDoc{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return oidcDiscoveryDoc{}, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return oidcDiscoveryDoc{}, apierr.New("oidc_discovery_failed", fmt.Sprintf("OIDC discovery failed (%d)", res.StatusCode), http.StatusBadGateway, nil)
	}
	var discovery oidcDiscoveryDoc
	if err := json.Unmarshal(data, &discovery); err != nil {
		return oidcDiscoveryDoc{}, err
	}
	if discovery.AuthorizationEndpoint == "" || discovery.TokenEndpoint == "" || discovery.JwksURI == "" {
		return oidcDiscoveryDoc{}, apierr.New("oidc_discovery_invalid", "OIDC discovery document is missing endpoints", http.StatusBadGateway, nil)
	}
	oidcDiscoveryMu.Lock()
	oidcDiscoveryCache[config.Issuer] = discovery
	oidcDiscoveryMu.Unlock()
	return discovery, nil
}

func oidcRedirectURL(config oidcConfig, r *http.Request) string {
	if config.RedirectURL != "" {
		return config.RedirectURL
	}
	proto := "http"
	if forwarded := r.Header.Get("x-forwarded-proto"); forwarded != "" {
		proto = strings.Split(forwarded, ",")[0]
	}
	host := r.Header.Get("x-forwarded-host")
	if host == "" {
		host = r.Host
	}
	if host == "" {
		host = "localhost"
	}
	return proto + "://" + host + "/api/v1/auth/oidc/callback"
}

func pkcePair() (verifier, challenge string) {
	verifier = ids.Token(48)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge
}

func oidcExchangeCode(ctx context.Context, config oidcConfig, code, verifier, redirectURI string) (string, error) {
	discovery, err := oidcDiscovery(ctx, config)
	if err != nil {
		return "", err
	}
	values := url.Values{}
	values.Set("grant_type", "authorization_code")
	values.Set("code", code)
	values.Set("redirect_uri", redirectURI)
	values.Set("client_id", config.ClientID)
	values.Set("client_secret", config.ClientSecret)
	values.Set("code_verifier", verifier)
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, discovery.TokenEndpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	res, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", apierr.New("oidc_token_failed", fmt.Sprintf("OIDC token exchange failed (%d)", res.StatusCode), http.StatusBadGateway, nil)
	}
	var payload struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", err
	}
	if payload.IDToken == "" {
		return "", apierr.New("oidc_token_missing", "OIDC provider did not return an ID token", http.StatusBadGateway, nil)
	}
	return payload.IDToken, nil
}

type jsonWebKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func oidcVerifyIDToken(ctx context.Context, config oidcConfig, idToken string) (map[string]any, error) {
	discovery, err := oidcDiscovery(ctx, config)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("Invalid compact JWS")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, err
	}
	var hashFunc func() hash.Hash
	var cryptoHash crypto.Hash
	switch header.Alg {
	case "RS256":
		hashFunc = sha256.New
		cryptoHash = crypto.SHA256
	case "RS384":
		hashFunc = sha512.New384
		cryptoHash = crypto.SHA384
	case "RS512":
		hashFunc = sha512.New
		cryptoHash = crypto.SHA512
	default:
		return nil, fmt.Errorf("Unsupported JWT alg %q", header.Alg)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, discovery.JwksURI, nil)
	if err != nil {
		return nil, err
	}
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	jwksData, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("OIDC JWKS request failed (%d)", res.StatusCode)
	}
	var jwks struct {
		Keys []jsonWebKey `json:"keys"`
	}
	if err := json.Unmarshal(jwksData, &jwks); err != nil {
		return nil, err
	}
	var publicKey *rsa.PublicKey
	for _, key := range jwks.Keys {
		if key.Kty != "RSA" {
			continue
		}
		if header.Kid != "" && key.Kid != header.Kid {
			continue
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(key.N)
		if err != nil {
			continue
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(key.E)
		if err != nil {
			continue
		}
		publicKey = &rsa.PublicKey{
			N: new(big.Int).SetBytes(nBytes),
			E: int(new(big.Int).SetBytes(eBytes).Int64()),
		}
		break
	}
	if publicKey == nil {
		return nil, errors.New("JWKS no matching key found")
	}
	h := hashFunc()
	_, _ = h.Write([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(publicKey, cryptoHash, h.Sum(nil), signature); err != nil {
		return nil, errors.New("JWT signature verification failed")
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims map[string]any
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, err
	}
	expectedIssuer := discovery.Issuer
	if expectedIssuer == "" {
		expectedIssuer = config.Issuer
	}
	if issuer, _ := claims["iss"].(string); issuer != expectedIssuer {
		return nil, fmt.Errorf("JWT iss claim mismatch: %q", issuer)
	}
	audienceOK := false
	switch aud := claims["aud"].(type) {
	case string:
		audienceOK = aud == config.ClientID
	case []any:
		for _, entry := range aud {
			if str, ok := entry.(string); ok && str == config.ClientID {
				audienceOK = true
				break
			}
		}
	}
	if !audienceOK {
		return nil, errors.New("JWT aud claim does not include this client")
	}
	now := float64(time.Now().Unix())
	if exp, ok := claims["exp"].(float64); ok && now >= exp {
		return nil, errors.New("JWT expired")
	}
	if nbf, ok := claims["nbf"].(float64); ok && now < nbf {
		return nil, errors.New("JWT not active yet")
	}
	return claims, nil
}

func oidcEncodeComponent(value string) string {
	encoded := strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
	replacer := strings.NewReplacer("%21", "!", "%2A", "*", "%27", "'", "%28", "(", "%29", ")", "%7E", "~")
	return replacer.Replace(encoded)
}

func redirectLocation(w http.ResponseWriter, location string) {
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) error {
	config := oidcConfigFromEnv()
	if !config.Enabled {
		return apierr.New("oidc_disabled", "OIDC is not configured", http.StatusNotFound, nil)
	}
	discovery, err := oidcDiscovery(r.Context(), config)
	if err != nil {
		return err
	}
	stateBytes := make([]byte, 16)
	_, _ = rand.Read(stateBytes)
	state := hex.EncodeToString(stateBytes)
	verifier, challenge := pkcePair()
	redirectURI := oidcRedirectURL(config, r)
	secure := false
	if forwarded := r.Header.Get("x-forwarded-proto"); forwarded != "" && strings.Split(forwarded, ",")[0] == "https" {
		secure = true
	}
	for _, cookie := range []*http.Cookie{
		{Name: "whydah-oidc-state", Value: state, Path: "/api/v1/auth/oidc", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 600, Secure: secure},
		{Name: "whydah-oidc-verifier", Value: verifier, Path: "/api/v1/auth/oidc", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 600, Secure: secure},
	} {
		http.SetCookie(w, cookie)
	}
	authorizationURL, err := url.Parse(discovery.AuthorizationEndpoint)
	if err != nil {
		return err
	}
	query := authorizationURL.Query()
	query.Set("client_id", config.ClientID)
	query.Set("response_type", "code")
	query.Set("redirect_uri", redirectURI)
	query.Set("scope", config.Scopes)
	query.Set("state", state)
	query.Set("code_challenge", challenge)
	query.Set("code_challenge_method", "S256")
	authorizationURL.RawQuery = query.Encode()
	redirectLocation(w, authorizationURL.String())
	return nil
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) error {
	config := oidcConfigFromEnv()
	if !config.Enabled {
		redirectLocation(w, "/?oidc_error=OIDC+is+not+configured")
		return nil
	}
	query := r.URL.Query()
	fail := func(message string) error {
		redirectLocation(w, "/?oidc_error="+oidcEncodeComponent(message))
		return nil
	}
	if errorCode := query.Get("error"); errorCode != "" {
		message := query.Get("error_description")
		if message == "" {
			message = errorCode
		}
		return fail(message)
	}
	code := query.Get("code")
	state := query.Get("state")
	stateCookie, stateErr := r.Cookie("whydah-oidc-state")
	verifierCookie, verifierErr := r.Cookie("whydah-oidc-verifier")
	expectedState := ""
	if stateErr == nil {
		expectedState = stateCookie.Value
	}
	verifier := ""
	if verifierErr == nil {
		verifier = verifierCookie.Value
	}
	if code == "" || state == "" || expectedState == "" || state != expectedState || verifier == "" {
		return fail("Invalid or expired sign-in response")
	}
	redirectURI := oidcRedirectURL(config, r)
	idToken, err := oidcExchangeCode(r.Context(), config, code, verifier, redirectURI)
	if err != nil {
		s.logger.Warn("OIDC sign-in failed", "err", err)
		return fail(err.Error())
	}
	claims, err := oidcVerifyIDToken(r.Context(), config, idToken)
	if err != nil {
		s.logger.Warn("OIDC sign-in failed", "err", err)
		return fail(err.Error())
	}
	subject, _ := claims["sub"].(string)
	if subject == "" {
		return fail("OIDC response had no subject")
	}
	groups := []string{}
	switch value := claims["groups"].(type) {
	case []any:
		for _, entry := range value {
			groups = append(groups, fmt.Sprint(entry))
		}
	case string:
		groups = append(groups, value)
	}
	role := config.DefaultRole
	if config.AdminGroup != "" {
		for _, group := range groups {
			if group == config.AdminGroup {
				role = auth.RoleAdmin
				break
			}
		}
	}
	username := ""
	if value, ok := claims["preferred_username"].(string); ok {
		username = value
	} else if value, ok := claims["name"].(string); ok {
		username = value
	}
	email := ""
	if value, ok := claims["email"].(string); ok {
		email = value
	}
	session, err := s.auth.LoginOIDC(r.Context(), auth.OIDCInput{
		Issuer: config.Issuer, Subject: subject, Username: username, Email: email, Role: role,
	}, auth.Meta{IP: s.clientIP(r), UserAgent: r.UserAgent()})
	if err != nil {
		s.logger.Warn("OIDC sign-in failed", "err", err)
		return fail(err.Error())
	}
	settings, err := s.settings.Load(r.Context(), false)
	if err != nil {
		return err
	}
	s.setSessionCookie(w, session.Token, settings.Auth.SessionIdleMinutes*60)
	for _, name := range []string{"whydah-oidc-state", "whydah-oidc-verifier"} {
		http.SetCookie(w, &http.Cookie{
			Name: name, Value: "", Path: "/api/v1/auth/oidc", MaxAge: -1, Expires: time.Unix(0, 0),
		})
	}
	redirectLocation(w, "/")
	return nil
}
