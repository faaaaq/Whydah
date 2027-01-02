package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/vpn"
)

func (s *Server) assertVPNEnabled() error {
	if !s.modules.IsEnabled("vpn") {
		return apierr.BadRequest("The VPN module is not enabled in this deployment", nil)
	}
	return nil
}

func vpnStatusState(status any) string {
	switch value := status.(type) {
	case *vpn.ServiceStatus:
		return string(value.State)
	case vpn.ServiceStatus:
		return string(value.State)
	case map[string]any:
		if state, ok := value["state"].(string); ok {
			return state
		}
	}
	return ""
}

func (s *Server) vpnStatus(ctx context.Context, force bool) (any, error) {
	if !s.modules.IsEnabled("vpn") {
		return map[string]any{"state": "disabled", "provider": nil, "isolationVerified": false}, nil
	}
	if s.vpnSvc == nil {
		return map[string]any{"state": "disabled", "provider": nil, "isolationVerified": false}, nil
	}
	return s.vpnSvc.Status(ctx, force)
}

func (s *Server) handleVPNStatus(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	status, err := s.vpnStatus(r.Context(), true)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleVPNProviders(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	out := []map[string]any{}
	if s.vpnSvc != nil {
		for _, provider := range s.vpnSvc.Registry().List() {
			out = append(out, map[string]any{
				"id": provider.ID(), "label": provider.Label(), "protocol": provider.Protocol(),
			})
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleVPNServers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	servers := []vpn.Server{}
	if s.vpnSvc != nil {
		config, err := s.vpnSvc.ActiveConfig(r.Context())
		if err != nil {
			return err
		}
		if config != nil {
			if adapter, ok := s.vpnSvc.Registry().TryGet(config.Provider); ok {
				list, err := adapter.ListServers(r.Context())
				if err != nil {
					return err
				}
				if list != nil {
					servers = list
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, servers)
	return nil
}

func (s *Server) handleVPNConnect(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	serverID, err := optionalString(body, "serverId")
	if err != nil {
		return err
	}
	country, err := optionalString(body, "country")
	if err != nil {
		return err
	}
	serverValue := ""
	if serverID != nil {
		serverValue = *serverID
	}
	countryValue := ""
	if country != nil {
		countryValue = *country
	}
	if s.vpnSvc == nil {
		return errors.New("No VPN provider is configured")
	}
	if err := s.vpnSvc.Connect(r.Context(), serverValue, countryValue); err != nil {
		return err
	}
	target := serverValue
	if target == "" {
		target = countryValue
	}
	if target == "" {
		target = "auto"
	}
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "vpn.connect", &target, nil, s.clientIP(r))
	var portForward any
	if s.vpnPortForward != nil {
		updated, pfErr := s.vpnPortForward.EnsureFresh(r.Context())
		if pfErr != nil {
			s.logger.Warn("VPN forwarded-port refresh failed", "err", pfErr)
		} else if updated != nil {
			portForward = updated
		}
	}
	status, err := s.vpnSvc.Status(r.Context(), true)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		*vpn.ServiceStatus
		PortForward any `json:"portForward"`
	}{ServiceStatus: status, PortForward: portForward})
	return nil
}

func (s *Server) handleVPNDisconnect(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	if s.vpnSvc == nil {
		writeJSON(w, http.StatusOK, map[string]any{"state": "disconnected", "provider": nil, "isolationVerified": false})
		return nil
	}
	if err := s.vpnSvc.Disconnect(r.Context()); err != nil {
		return err
	}
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "vpn.disconnect", nil, nil, s.clientIP(r))
	status, err := s.vpnSvc.Status(r.Context(), true)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleVPNTestLeak(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	if s.vpnSvc == nil {
		writeJSON(w, http.StatusOK, vpn.LeakResult{Isolated: false, PublicIP: nil, Detail: "No VPN configured"})
		return nil
	}
	result, err := s.vpnSvc.TestLeak(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleListVPNConfigs(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	rows, err := s.queryMaps(r.Context(),
		`SELECT id, provider, protocol, server, country, scope, enabled, auto_reconnect,
		        port_provider, port_internal_ipv4, forwarded_port, port_expires_at, port_updated_at,
		        (port_token_enc IS NOT NULL) AS has_port_token
		 FROM vpn_configs`)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

type vpnPortForwardInput struct {
	Provider     string
	Token        *string
	InternalIPv4 *string
	Enabled      bool
}

func parsePortForwardInput(raw any) (*vpnPortForwardInput, error) {
	if raw == nil {
		return nil, validationError("portForwarding", "Invalid input: expected object, received null")
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, validationError("portForwarding", "Invalid input: expected object, received "+jsonTypeName(raw))
	}
	out := &vpnPortForwardInput{Provider: "azire", Enabled: true}
	if value, present := object["provider"]; present {
		str, ok := value.(string)
		if !ok {
			return nil, validationError("portForwarding.provider", "Invalid input: expected string, received "+jsonTypeName(value))
		}
		if str != "azire" {
			return nil, validationError("portForwarding.provider", `Invalid literal value, expected "azire"`)
		}
		out.Provider = str
	}
	token, err := optionalString(object, "token")
	if err != nil {
		return nil, prefixValidationPath(err, "portForwarding.")
	}
	out.Token = token
	internalIPv4, err := optionalString(object, "internalIpv4")
	if err != nil {
		return nil, prefixValidationPath(err, "portForwarding.")
	}
	out.InternalIPv4 = internalIPv4
	if value, present := object["enabled"]; present {
		b, ok := value.(bool)
		if !ok {
			return nil, validationError("portForwarding.enabled", "Invalid input: expected boolean, received "+jsonTypeName(value))
		}
		out.Enabled = b
	}
	return out, nil
}

// prefixValidationPath rewrites the validation path for nested fields.
func prefixValidationPath(err error, prefix string) error {
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) {
		return err
	}
	if details, ok := apiErr.Details.([]map[string]string); ok {
		out := make([]map[string]string, 0, len(details))
		for _, item := range details {
			out = append(out, map[string]string{"path": prefix + item["path"], "message": item["message"]})
		}
		return apierr.Validation(out)
	}
	return err
}

func optionalBoolDefault(body map[string]any, field string, fallback bool) (bool, error) {
	value, present := body[field]
	if !present {
		return fallback, nil
	}
	b, ok := value.(bool)
	if !ok {
		return false, validationError(field, "Invalid input: expected boolean, received "+jsonTypeName(value))
	}
	return b, nil
}

func optionalEnumDefault(body map[string]any, field string, allowed []string, fallback string) (string, error) {
	value, present := body[field]
	if !present {
		return fallback, nil
	}
	str, ok := value.(string)
	if !ok {
		return "", validationError(field, "Invalid input: expected string, received "+jsonTypeName(value))
	}
	for _, candidate := range allowed {
		if str == candidate {
			return str, nil
		}
	}
	return "", validationError(field, fmt.Sprintf("Invalid option: expected one of %q", allowed))
}

func (s *Server) handleSaveVPNConfig(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	provider, err := requiredBodyEnum(body, "provider", []string{"embedded", "mullvad", "wireguard", "openvpn"})
	if err != nil {
		return err
	}
	protocol, err := optionalEnumDefault(body, "protocol", []string{"wireguard", "openvpn"}, "wireguard")
	if err != nil {
		return err
	}
	server, err := optionalString(body, "server")
	if err != nil {
		return err
	}
	country, err := optionalString(body, "country")
	if err != nil {
		return err
	}
	configValue, err := optionalString(body, "config")
	if err != nil {
		return err
	}
	scope, err := optionalEnumDefault(body, "scope", []string{"torrent", "usenet", "both", "everything"}, "torrent")
	if err != nil {
		return err
	}
	enabled, err := optionalBoolDefault(body, "enabled", true)
	if err != nil {
		return err
	}
	autoReconnect, err := optionalBoolDefault(body, "autoReconnect", true)
	if err != nil {
		return err
	}
	var portForward *vpnPortForwardInput
	if raw, present := body["portForwarding"]; present {
		portForward, err = parsePortForwardInput(raw)
		if err != nil {
			return err
		}
	}
	if s.secrets == nil {
		return errors.New("secret box is not configured")
	}

	var existingID string
	var existingConfigEnc sql.NullString
	err = s.db.QueryRow(r.Context(), `SELECT id, config_enc FROM vpn_configs LIMIT 1`).Scan(&existingID, &existingConfigEnc)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	id := ""
	if value, err := optionalString(body, "id"); err != nil {
		return err
	} else if value != nil {
		id = *value
	} else if existingID != "" {
		id = existingID
	} else {
		id = "vpn-" + strconv.FormatInt(time.Now().UnixMilli(), 36)
	}

	configChanged := false
	if configValue != nil && *configValue != "" {
		if !existingConfigEnc.Valid || existingConfigEnc.String == "" {
			configChanged = true
		} else {
			plaintext, err := s.secrets.Decrypt(existingConfigEnc.String)
			if err != nil {
				return err
			}
			configChanged = string(plaintext) != *configValue
		}
	}
	var configEnc any
	if configValue != nil && *configValue != "" {
		encrypted, err := s.secrets.EncryptString(*configValue)
		if err != nil {
			return err
		}
		configEnc = encrypted
	}
	var tokenEnc any
	if portForward != nil && portForward.Token != nil && *portForward.Token != "" {
		encrypted, err := s.secrets.EncryptString(*portForward.Token)
		if err != nil {
			return err
		}
		tokenEnc = encrypted
	}
	var ipv4 *string
	if portForward != nil && portForward.InternalIPv4 != nil {
		ipv4 = portForward.InternalIPv4
	} else if configValue != nil && *configValue != "" {
		ipv4 = configIPv4Value(*configValue)
	}
	var ipv4Value any
	if ipv4 != nil {
		ipv4Value = *ipv4
	}
	var portProvider any
	if portForward != nil {
		portProvider = portForward.Provider
	}
	var serverValue, countryValue any
	if server != nil {
		serverValue = *server
	}
	if country != nil {
		countryValue = *country
	}
	enabledValue := 0
	if enabled {
		enabledValue = 1
	}
	autoReconnectValue := 0
	if autoReconnect {
		autoReconnectValue = 1
	}
	err = s.db.Tx(r.Context(), func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(r.Context(), `DELETE FROM vpn_configs WHERE id <> ?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(),
			`INSERT INTO vpn_configs (id, provider, protocol, server, country, config_enc, scope, enabled, auto_reconnect, port_provider, port_token_enc, port_internal_ipv4)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO UPDATE SET provider = excluded.provider, protocol = excluded.protocol, server = excluded.server, country = excluded.country,
			   config_enc = COALESCE(excluded.config_enc, vpn_configs.config_enc), scope = excluded.scope, enabled = excluded.enabled, auto_reconnect = excluded.auto_reconnect,
			   port_provider = COALESCE(excluded.port_provider, vpn_configs.port_provider),
			   port_token_enc = COALESCE(excluded.port_token_enc, vpn_configs.port_token_enc),
			   port_internal_ipv4 = COALESCE(excluded.port_internal_ipv4, vpn_configs.port_internal_ipv4)`,
			id, provider, protocol, serverValue, countryValue, configEnc, scope, enabledValue, autoReconnectValue,
			portProvider, tokenEnc, ipv4Value); err != nil {
			return err
		}
		if configChanged {
			if _, err := tx.Exec(r.Context(), `UPDATE vpn_configs SET forwarded_port = NULL, port_expires_at = NULL, port_updated_at = NULL WHERE id = ?`, id); err != nil {
				return err
			}
		}
		if portForward != nil && !portForward.Enabled {
			if _, err := tx.Exec(r.Context(),
				`UPDATE vpn_configs SET port_provider = NULL, port_token_enc = NULL, port_internal_ipv4 = NULL,
				   forwarded_port = NULL, port_expires_at = NULL, port_updated_at = NULL WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

// configIPv4Value mirrors configIpv4 in apps/server/src/routes/config.ts.
func configIPv4Value(config string) *string {
	lines := strings.Split(config, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(strings.ToLower(trimmed), "address") {
			continue
		}
		rest := strings.TrimSpace(trimmed[len("address"):])
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		value := strings.TrimSpace(rest[1:])
		first := strings.TrimSpace(strings.Split(value, ",")[0])
		if isIPv4(first) {
			return &first
		}
		return nil
	}
	return nil
}

func isIPv4(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 4 {
		return false
	}
	for _, part := range parts {
		if part == "" || len(part) > 3 {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
		if n, err := strconv.Atoi(part); err != nil || n < 0 || n > 255 {
			return false
		}
	}
	return true
}

func (s *Server) handleVPNPortForwardStatus(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	if s.vpnPortForward == nil {
		writeJSON(w, http.StatusOK, vpn.PortForwardStatus{})
		return nil
	}
	status, err := s.vpnPortForward.Status(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleVPNPortForwardRequest(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	if s.vpnPortForward == nil {
		return apierr.New("vpn_not_configured", "Configure a VPN before requesting a forwarded port", http.StatusBadRequest, nil)
	}
	result, err := s.vpnPortForward.Request(r.Context())
	if err != nil {
		return err
	}
	target := strconv.Itoa(result.Port)
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "vpn.port_forward", &target, nil, s.clientIP(r))
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleVPNPortForwardClear(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(),
		`UPDATE vpn_configs SET port_provider = NULL, port_token_enc = NULL, port_internal_ipv4 = NULL,
		   forwarded_port = NULL, port_expires_at = NULL, port_updated_at = NULL`); err != nil {
		return err
	}
	if s.vpnPortForward == nil {
		writeJSON(w, http.StatusOK, vpn.PortForwardStatus{})
		return nil
	}
	status, err := s.vpnPortForward.Status(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleDeleteVPNConfig(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.assertVPNEnabled(); err != nil {
		return err
	}
	id := r.PathValue("id")
	if s.vpnSvc != nil {
		if active, err := s.vpnSvc.ActiveConfig(r.Context()); err == nil && active != nil && active.ID == id {
			_ = s.vpnSvc.Disconnect(r.Context())
		}
	}
	if _, err := s.db.Exec(r.Context(), `DELETE FROM vpn_configs WHERE id = ?`, id); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}
