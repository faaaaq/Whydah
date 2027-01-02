package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

// EmbeddedOptions configures the embedded WireGuard control client.
type EmbeddedOptions struct {
	URL   string
	Token string
}

// EmbeddedProvider talks to deploy/embedded's VPN control API.
type EmbeddedProvider struct {
	url   string
	token string
}

// NewEmbeddedProvider creates an embedded WireGuard provider.
func NewEmbeddedProvider(opts EmbeddedOptions) *EmbeddedProvider {
	return &EmbeddedProvider{url: strings.TrimRight(opts.URL, "/"), token: opts.Token}
}

func (p *EmbeddedProvider) ID() string       { return "embedded" }
func (p *EmbeddedProvider) Version() string  { return "1.0.0" }
func (p *EmbeddedProvider) Label() string    { return "Built-in WireGuard" }
func (p *EmbeddedProvider) Protocol() string { return "wireguard" }

func (p *EmbeddedProvider) call(ctx context.Context, method, path string, body any) ([]byte, error) {
	return httpJSON(ctx, method, p.url+path, map[string]string{"x-whydah-vpn-token": p.token}, body, 45*time.Second)
}

func (p *EmbeddedProvider) ListServers(ctx context.Context) ([]Server, error) {
	return []Server{{ID: "configured", Name: "Configured tunnel", Country: "", Hostname: "wg0"}}, nil
}

func (p *EmbeddedProvider) Connect(ctx context.Context, server Server) error {
	if _, err := p.call(ctx, http.MethodPost, "/v1/up", map[string]any{}); err != nil {
		var apiErr *apierr.Error
		if errors.As(err, &apiErr) {
			return err
		}
		return apierr.New("vpn_connect_failed", err.Error(), http.StatusBadGateway, nil)
	}
	return nil
}

func (p *EmbeddedProvider) ConnectWithConfig(ctx context.Context, config string, scope Scope) error {
	if scope == "" {
		scope = ScopeTorrent
	}
	if _, err := p.call(ctx, http.MethodPost, "/v1/config", map[string]any{"config": config, "scope": string(scope)}); err != nil {
		return apierr.New("vpn_connect_failed", "Could not start the tunnel: "+err.Error(), http.StatusBadGateway, nil)
	}
	return nil
}

func (p *EmbeddedProvider) Disconnect(ctx context.Context) error {
	_, err := p.call(ctx, http.MethodPost, "/v1/down", map[string]any{})
	return err
}

func (p *EmbeddedProvider) Status(ctx context.Context) (Status, error) {
	data, err := p.call(ctx, http.MethodGet, "/v1/status", nil)
	if err != nil {
		return Status{State: StateError, LastError: err.Error()}, nil
	}
	var payload struct {
		State         string  `json:"state"`
		Endpoint      *string `json:"endpoint"`
		LastHandshake *int64  `json:"lastHandshake"`
		Killswitch    bool    `json:"killswitch"`
		Error         *string `json:"error"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return Status{State: StateError, LastError: err.Error()}, nil
	}
	state := StateDisconnected
	switch payload.State {
	case "connected":
		state = StateConnected
	case "error":
		state = StateError
	case "connecting":
		state = StateConnecting
	}
	status := Status{State: state}
	if payload.Endpoint != nil && *payload.Endpoint != "" {
		endpoint := *payload.Endpoint
		hostname := endpoint
		if index := strings.Index(endpoint, ":"); index >= 0 {
			hostname = endpoint[:index]
		}
		status.Server = &Server{ID: "configured", Name: endpoint, Country: "", Hostname: hostname}
	}
	isolated := payload.Killswitch
	status.Isolated = &isolated
	if payload.Error != nil {
		status.LastError = *payload.Error
	}
	return status, nil
}

func (p *EmbeddedProvider) PublicIP(ctx context.Context) (string, error) {
	data, err := p.call(ctx, http.MethodGet, "/v1/publicip", nil)
	if err != nil {
		return "", nil
	}
	var payload struct {
		IP *string `json:"ip"`
	}
	if err := json.Unmarshal(data, &payload); err != nil || payload.IP == nil {
		return "", nil
	}
	return *payload.IP, nil
}

// AzirePortForward requests a forwarded port from the embedded control API.
func (p *EmbeddedProvider) AzirePortForward(ctx context.Context, token, internalIPv4 string) (PortForwardResult, error) {
	data, err := p.call(ctx, http.MethodPost, "/v1/azire/portforward", map[string]any{"token": token, "internalIpv4": internalIPv4})
	if err != nil {
		return PortForwardResult{}, err
	}
	var payload struct {
		Port         int    `json:"port"`
		ExpiresAt    int64  `json:"expiresAt"`
		InternalIPv4 string `json:"internalIpv4"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return PortForwardResult{}, err
	}
	if payload.Port == 0 {
		return PortForwardResult{}, apierr.New("vpn_port_forward_failed", "Azire did not return a forwarded port", http.StatusBadGateway, nil)
	}
	result := PortForwardResult{Port: payload.Port, ExpiresAt: payload.ExpiresAt, InternalIPv4: payload.InternalIPv4}
	if result.InternalIPv4 == "" {
		result.InternalIPv4 = internalIPv4
	}
	return result, nil
}
