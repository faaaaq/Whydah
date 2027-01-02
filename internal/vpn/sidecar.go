package vpn

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
)

// ConfigFileProvider is the wireguard/openvpn sidecar provider.
type ConfigFileProvider struct {
	id         string
	label      string
	sidecarURL string
	sidecarKey string
}

// NewConfigFileProvider creates a config-file provider for "wireguard" or
// "openvpn".
func NewConfigFileProvider(id, label, sidecarURL, sidecarKey string) *ConfigFileProvider {
	if label == "" {
		if id == "wireguard" {
			label = "WireGuard (custom)"
		} else {
			label = "OpenVPN (custom)"
		}
	}
	return &ConfigFileProvider{id: id, label: label, sidecarURL: strings.TrimSpace(sidecarURL), sidecarKey: sidecarKey}
}

func (p *ConfigFileProvider) ID() string       { return p.id }
func (p *ConfigFileProvider) Version() string  { return "1.0.0" }
func (p *ConfigFileProvider) Label() string    { return p.label }
func (p *ConfigFileProvider) Protocol() string { return p.id }

func (p *ConfigFileProvider) ListServers(ctx context.Context) ([]Server, error) {
	if p.sidecarURL == "" {
		return []Server{}, nil
	}
	data, status, err := sidecarRequest(ctx, p.sidecarURL, p.sidecarKey, http.MethodGet, "/v1/conf", nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return []Server{}, nil
	}
	var payload struct {
		Configs []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"configs"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return []Server{}, nil
	}
	out := []Server{}
	for _, config := range payload.Configs {
		if config.Type != p.id {
			continue
		}
		out = append(out, Server{ID: config.Name, Name: config.Name, Country: "", Hostname: config.Name})
	}
	return out, nil
}

func (p *ConfigFileProvider) Connect(ctx context.Context, server Server) error {
	body := map[string]any{"vpn": p.id, "config": server.ID}
	_, status, err := sidecarRequest(ctx, p.sidecarURL, p.sidecarKey, http.MethodPost, "/v1/vpn/connection", body)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return apierr.New("vpn_connect_failed", fmt.Sprintf("Could not activate %s (%d)", server.ID, status), http.StatusBadGateway, nil)
	}
	return nil
}

func (p *ConfigFileProvider) Disconnect(ctx context.Context) error {
	_, _, err := sidecarRequest(ctx, p.sidecarURL, p.sidecarKey, http.MethodDelete, "/v1/vpn/connection", nil)
	return err
}

func (p *ConfigFileProvider) Status(ctx context.Context) (Status, error) {
	if p.sidecarURL == "" {
		return Status{State: StateDisconnected}, nil
	}
	data, _, err := sidecarRequest(ctx, p.sidecarURL, p.sidecarKey, http.MethodGet, "/v1/vpn/status", nil)
	if err != nil {
		return Status{State: StateError, LastError: err.Error()}, nil
	}
	var payload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return Status{State: StateError, LastError: err.Error()}, nil
	}
	return Status{State: parseStateFromSidecar(payload.Status)}, nil
}

func (p *ConfigFileProvider) PublicIP(ctx context.Context) (string, error) {
	if p.sidecarURL == "" {
		return "", nil
	}
	data, status, err := sidecarRequest(ctx, p.sidecarURL, p.sidecarKey, http.MethodGet, "/v1/publicip/ip", nil)
	if err != nil || status < 200 || status >= 300 {
		return "", nil
	}
	var payload struct {
		PublicIP *string `json:"public_ip"`
	}
	if err := json.Unmarshal(data, &payload); err != nil || payload.PublicIP == nil {
		return "", nil
	}
	return *payload.PublicIP, nil
}
