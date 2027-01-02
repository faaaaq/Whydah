package vpn

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

// mullvadRelayURL is a variable so tests can point at a local server.
var mullvadRelayURL = "https://api.mullvad.net/public/relays/wireguard/v1/"

// MullvadOptions configures the Mullvad provider.
type MullvadOptions struct {
	SidecarURL string
	SidecarKey string
	Account    string
}

// MullvadProvider connects to Mullvad relays through the VPN sidecar.
type MullvadProvider struct {
	sidecarURL string
	sidecarKey string
	account    string
}

// NewMullvadProvider creates a Mullvad provider.
func NewMullvadProvider(opts MullvadOptions) *MullvadProvider {
	return &MullvadProvider{sidecarURL: opts.SidecarURL, sidecarKey: opts.SidecarKey, account: opts.Account}
}

func (p *MullvadProvider) ID() string       { return "mullvad" }
func (p *MullvadProvider) Version() string  { return "1.0.0" }
func (p *MullvadProvider) Label() string    { return "Mullvad" }
func (p *MullvadProvider) Protocol() string { return "wireguard" }

// ListServers fetches relay locations from the public Mullvad API.
func (p *MullvadProvider) ListServers(ctx context.Context) ([]Server, error) {
	data, err := httpJSON(ctx, http.MethodGet, mullvadRelayURL, nil, nil, 20*time.Second)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Locations map[string]struct {
			Country  string `json:"country"`
			City     string `json:"city"`
			Hostname string `json:"hostname"`
		} `json:"locations"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(payload.Locations))
	for code := range payload.Locations {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	out := make([]Server, 0, len(codes))
	for _, code := range codes {
		location := payload.Locations[code]
		hostname := location.Hostname
		if hostname == "" {
			hostname = fmt.Sprintf("us-%s-wg-001", code)
		}
		country := location.Country
		if country == "" {
			country = code
		}
		city := location.City
		if city == "" {
			city = code
		}
		out = append(out, Server{ID: code, Name: country + " - " + city, Country: country, City: location.City, Hostname: hostname})
	}
	if len(out) == 0 {
		out = append(out,
			Server{ID: "usa-nyc-wg-101", Name: "USA - New York", Country: "USA", City: "New York", Hostname: "us-nyc-wg-101.relays.mullvad.net"},
			Server{ID: "usa-sea-wg-101", Name: "USA - Seattle", Country: "USA", City: "Seattle", Hostname: "us-sea-wg-101.relays.mullvad.net"},
			Server{ID: "usa-lax-wg-101", Name: "USA - Los Angeles", Country: "USA", City: "Los Angeles", Hostname: "us-lax-wg-101.relays.mullvad.net"},
		)
	}
	return out, nil
}

func (p *MullvadProvider) Connect(ctx context.Context, server Server) error {
	body := map[string]any{
		"provider":  "mullvad",
		"wireguard": map[string]any{"hostname": server.Hostname},
		"account":   p.account,
	}
	_, status, err := sidecarRequest(ctx, p.sidecarURL, p.sidecarKey, http.MethodPost, "/v1/vpn/connection", body)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return apierr.New("vpn_connect_failed", fmt.Sprintf("VPN sidecar rejected connection (%d)", status), http.StatusBadGateway, nil)
	}
	return nil
}

func (p *MullvadProvider) Disconnect(ctx context.Context) error {
	_, status, err := sidecarRequest(ctx, p.sidecarURL, p.sidecarKey, http.MethodDelete, "/v1/vpn/connection", nil)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return apierr.New("vpn_disconnect_failed", fmt.Sprintf("VPN sidecar refused disconnect (%d)", status), http.StatusBadGateway, nil)
	}
	return nil
}

func (p *MullvadProvider) Status(ctx context.Context) (Status, error) {
	if p.sidecarURL == "" {
		return Status{State: StateDisconnected}, nil
	}
	data, _, err := sidecarRequest(ctx, p.sidecarURL, p.sidecarKey, http.MethodGet, "/v1/vpn/status", nil)
	if err != nil {
		return Status{State: StateError, LastError: err.Error()}, nil
	}
	var payload struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return Status{State: StateError, LastError: err.Error()}, nil
	}
	return Status{State: parseStateFromSidecar(payload.Status), LastError: payload.Error}, nil
}

func (p *MullvadProvider) PublicIP(ctx context.Context) (string, error) {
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
