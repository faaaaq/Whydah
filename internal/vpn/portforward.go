package vpn

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
)

// PortForwardClient is the subset of a torrent client adapter needed to
// apply a forwarded listen port.
type PortForwardClient interface {
	ID() string
	Kind() string
	SetListenPort(ctx context.Context, port int) error
}

// PortForwardOptions configures managed port forwarding.
type PortForwardOptions struct {
	DB       *db.Raw
	Logger   *slog.Logger
	Secrets  *secretbox.Box
	Registry *providers.Registry[Provider]
	Clients  func() []PortForwardClient
}

// PortForwardStatus mirrors VpnPortForwardStatus.
type PortForwardStatus struct {
	Provider     *string `json:"provider"`
	InternalIPv4 *string `json:"internalIpv4"`
	HasToken     bool    `json:"hasToken"`
	Port         *int    `json:"port"`
	ExpiresAt    *int64  `json:"expiresAt"`
	UpdatedAt    *int64  `json:"updatedAt"`
}

// PortForward requests and applies forwarded ports.
type PortForward struct {
	db       *db.Raw
	logger   *slog.Logger
	secrets  *secretbox.Box
	registry *providers.Registry[Provider]
	clients  func() []PortForwardClient
}

// NewPortForward creates the port-forward service.
func NewPortForward(opts PortForwardOptions) *PortForward {
	return &PortForward{db: opts.DB, logger: opts.Logger, secrets: opts.Secrets, registry: opts.Registry, clients: opts.Clients}
}

// SetClients installs a provider for torrent clients (used once the download
// client registry is wired in).
func (p *PortForward) SetClients(fn func() []PortForwardClient) { p.clients = fn }

// Status returns the first VPN config's port-forwarding state.
func (p *PortForward) Status(ctx context.Context) (PortForwardStatus, error) {
	var provider, internalIPv4, tokenEnc sql.NullString
	var port, expiresAt, updatedAt sql.NullInt64
	err := p.db.QueryRow(ctx,
		`SELECT port_provider, port_internal_ipv4, port_token_enc, forwarded_port, port_expires_at, port_updated_at
		 FROM vpn_configs LIMIT 1`).
		Scan(&provider, &internalIPv4, &tokenEnc, &port, &expiresAt, &updatedAt)
	status := PortForwardStatus{}
	if errors.Is(err, sql.ErrNoRows) {
		return status, nil
	}
	if err != nil {
		return status, err
	}
	if provider.Valid {
		value := provider.String
		status.Provider = &value
	}
	if internalIPv4.Valid {
		value := internalIPv4.String
		status.InternalIPv4 = &value
	}
	status.HasToken = tokenEnc.Valid && tokenEnc.String != ""
	if port.Valid {
		value := int(port.Int64)
		status.Port = &value
	}
	if expiresAt.Valid {
		value := expiresAt.Int64
		status.ExpiresAt = &value
	}
	if updatedAt.Valid {
		value := updatedAt.Int64
		status.UpdatedAt = &value
	}
	return status, nil
}

// Request asks the embedded provider for a fresh forwarded port.
func (p *PortForward) Request(ctx context.Context) (PortForwardResult, error) {
	var id string
	var provider, internalIPv4, tokenEnc sql.NullString
	err := p.db.QueryRow(ctx,
		`SELECT id, port_provider, port_internal_ipv4, port_token_enc FROM vpn_configs LIMIT 1`).
		Scan(&id, &provider, &internalIPv4, &tokenEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return PortForwardResult{}, apierr.New("vpn_not_configured", "Configure a VPN before requesting a forwarded port", http.StatusBadRequest, nil)
	}
	if err != nil {
		return PortForwardResult{}, err
	}
	if !provider.Valid || provider.String != "azire" {
		return PortForwardResult{}, apierr.New("vpn_port_forward_unsupported", "The active VPN does not support managed port forwarding", http.StatusBadRequest, nil)
	}
	if !tokenEnc.Valid || tokenEnc.String == "" {
		return PortForwardResult{}, apierr.New("azire_token_missing", "Save an Azire API token first", http.StatusBadRequest, nil)
	}
	if !internalIPv4.Valid || internalIPv4.String == "" {
		return PortForwardResult{}, apierr.New("azire_address_missing", "Save the tunnel's internal IPv4 address first", http.StatusBadRequest, nil)
	}
	adapter, ok := p.registry.TryGet("embedded")
	if !ok {
		return PortForwardResult{}, apierr.New("vpn_port_forward_unsupported", "Managed port forwarding needs the embedded WireGuard provider", http.StatusBadRequest, nil)
	}
	embedded, ok := adapter.(*EmbeddedProvider)
	if !ok {
		return PortForwardResult{}, apierr.New("vpn_port_forward_unsupported", "Managed port forwarding needs the embedded WireGuard provider", http.StatusBadRequest, nil)
	}
	token, err := decryptNullable(p.secrets, tokenEnc)
	if err != nil {
		return PortForwardResult{}, err
	}
	if token == "" {
		return PortForwardResult{}, apierr.New("azire_token_missing", "Save an Azire API token first", http.StatusBadRequest, nil)
	}
	result, err := embedded.AzirePortForward(ctx, token, internalIPv4.String)
	if err != nil {
		return PortForwardResult{}, err
	}
	now := time.Now().UnixMilli()
	if _, err := p.db.Exec(ctx,
		`UPDATE vpn_configs SET forwarded_port = ?, port_expires_at = ?, port_internal_ipv4 = ?, port_updated_at = ? WHERE id = ?`,
		result.Port, result.ExpiresAt, result.InternalIPv4, now, id); err != nil {
		return PortForwardResult{}, err
	}
	p.applyListenPort(ctx, result.Port)
	expires := time.UnixMilli(result.ExpiresAt).UTC().Format("2006-01-02T15:04:05.000Z")
	_, _ = p.db.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'vpn', ?, ?)`,
		ids.NewULID(), now, fmt.Sprintf("AzireVPN forwarded port %d", result.Port),
		fmt.Sprintf("Inbound peer port %d applied to qBittorrent (expires %s)", result.Port, expires))
	return result, nil
}

// EnsureFresh renews the forwarded port when it is missing or expires within
// a week.
func (p *PortForward) EnsureFresh(ctx context.Context) (*PortForwardResult, error) {
	status, err := p.Status(ctx)
	if err != nil {
		return nil, err
	}
	if !status.HasToken || status.Provider == nil || *status.Provider != "azire" {
		return nil, nil
	}
	const week = 7 * 24 * 60 * 60 * 1000
	if status.Port != nil && status.ExpiresAt != nil && *status.ExpiresAt-time.Now().UnixMilli() > week {
		return nil, nil
	}
	if p.logger != nil {
		p.logger.Info("renewing VPN forwarded port", "port", status.Port, "expiresAt", status.ExpiresAt)
	}
	result, err := p.Request(ctx)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (p *PortForward) applyListenPort(ctx context.Context, port int) {
	if p.clients == nil {
		return
	}
	for _, adapter := range p.clients() {
		if adapter.Kind() != "torrent" {
			continue
		}
		if err := adapter.SetListenPort(ctx, port); err != nil && p.logger != nil {
			p.logger.Warn("could not apply the forwarded port to the torrent client", "adapter", adapter.ID(), "err", err)
		}
	}
}

var ipv4Pattern = regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`)

// configIPv4 extracts the first IPv4 Address from a WireGuard config.
func configIPv4(config string) *string {
	pattern := regexp.MustCompile(`(?im)^\s*Address\s*=\s*(.+)$`)
	match := pattern.FindStringSubmatch(config)
	if len(match) < 2 {
		return nil
	}
	first := strings.TrimSpace(strings.Split(match[1], ",")[0])
	if first == "" || !ipv4Pattern.MatchString(first) {
		return nil
	}
	return &first
}
