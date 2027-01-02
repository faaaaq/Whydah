package vpn

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
)

// RegistryOptions configures the built-in VPN provider registry.
type RegistryOptions struct {
	SidecarURL     string
	SidecarKey     string
	ControlURL     string
	ControlToken   string
	MullvadAccount string
}

// NewRegistry registers the same built-in providers the Node container does.
func NewRegistry(logger *slog.Logger, opts RegistryOptions) (*providers.Registry[Provider], error) {
	registry := providers.NewRegistry[Provider]("vpn", "1", logger)
	base := []Provider{
		NewMullvadProvider(MullvadOptions{SidecarURL: opts.SidecarURL, SidecarKey: opts.SidecarKey, Account: opts.MullvadAccount}),
		NewConfigFileProvider("wireguard", "", opts.SidecarURL, opts.SidecarKey),
		NewConfigFileProvider("openvpn", "", opts.SidecarURL, opts.SidecarKey),
	}
	for _, provider := range base {
		if err := registry.Register(provider); err != nil {
			return nil, err
		}
	}
	if opts.ControlURL != "" && opts.ControlToken != "" {
		if err := registry.Register(NewEmbeddedProvider(EmbeddedOptions{URL: opts.ControlURL, Token: opts.ControlToken})); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

// Options configures the VPN service.
type Options struct {
	DB                *db.Raw
	Registry          *providers.Registry[Provider]
	Logger            *slog.Logger
	Secrets           *secretbox.Box
	Events            *events.Bus
	IsolationVerified func() bool
	PollMs            int
}

// ServiceStatus is VpnService.status output: provider status plus which
// provider produced it and whether the deployment is network-isolated.
type ServiceStatus struct {
	Status
	Provider          *string `json:"provider"`
	IsolationVerified bool    `json:"isolationVerified"`
}

// LeakResult is the /vpn/test-leak payload.
type LeakResult struct {
	Isolated bool    `json:"isolated"`
	PublicIP *string `json:"publicIp"`
	Detail   string  `json:"detail"`
}

// Service tracks the active VPN configuration and polls provider status.
type Service struct {
	db                *db.Raw
	registry          *providers.Registry[Provider]
	logger            *slog.Logger
	secrets           *secretbox.Box
	events            *events.Bus
	isolationVerified func() bool
	pollMs            int

	mu           sync.Mutex
	lastStatus   Status
	lastProvider *string
	lastCheck    int64
	stopCh       chan struct{}
}

// NewService creates a VPN service.
func NewService(opts Options) *Service {
	isolation := opts.IsolationVerified
	if isolation == nil {
		isolation = func() bool { return false }
	}
	pollMs := opts.PollMs
	if pollMs <= 0 {
		pollMs = 30_000
	}
	return &Service{
		db: opts.DB, registry: opts.Registry, logger: opts.Logger, secrets: opts.Secrets, events: opts.Events,
		isolationVerified: isolation, pollMs: pollMs,
		lastStatus: Status{State: StateDisconnected},
	}
}

// Registry exposes the provider registry (used by port forwarding and routes).
func (s *Service) Registry() *providers.Registry[Provider] { return s.registry }

// ActiveConfig returns the highest-priority enabled VPN configuration.
func (s *Service) ActiveConfig(ctx context.Context) (*Config, error) {
	var cfg Config
	var enabled int
	var server, country sql.NullString
	err := s.db.QueryRow(ctx,
		`SELECT id, provider, scope, enabled, server, country FROM vpn_configs WHERE enabled = 1
		 ORDER BY CASE scope WHEN 'everything' THEN 0 WHEN 'both' THEN 1 ELSE 2 END LIMIT 1`).
		Scan(&cfg.ID, &cfg.Provider, &cfg.Scope, &enabled, &server, &country)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cfg.Enabled = enabled != 0
	if server.Valid {
		value := server.String
		cfg.Server = &value
	}
	if country.Valid {
		value := country.String
		cfg.Country = &value
	}
	return &cfg, nil
}

// Status returns the current VPN status, cached for ten seconds unless forced.
func (s *Service) Status(ctx context.Context, force bool) (*ServiceStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UnixMilli()
	if !force && s.lastCheck != 0 && now-s.lastCheck < 10_000 {
		provider := s.lastProvider
		return &ServiceStatus{Status: s.lastStatus, Provider: provider, IsolationVerified: s.isolationVerified()}, nil
	}
	config, err := s.ActiveConfig(ctx)
	if err != nil {
		return nil, err
	}
	if config == nil {
		s.lastStatus = Status{State: StateDisconnected}
		s.lastProvider = nil
		s.lastCheck = now
		return &ServiceStatus{Status: Status{State: StateDisconnected}, Provider: nil, IsolationVerified: false}, nil
	}
	adapter, ok := s.registry.TryGet(config.Provider)
	if !ok {
		s.lastStatus = Status{State: StateError, LastError: fmt.Sprintf(`Unknown VPN provider "%s"`, config.Provider)}
		provider := config.Provider
		return &ServiceStatus{Status: s.lastStatus, Provider: &provider, IsolationVerified: s.isolationVerified()}, nil
	}
	status, err := adapter.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status.State == StateConnected {
		ip, err := adapter.PublicIP(ctx)
		if err != nil {
			return nil, err
		}
		if ip != "" {
			status.PublicIP = ip
		} else {
			status.PublicIP = ""
		}
	}
	isolated := s.isolationVerified()
	status.Isolated = &isolated
	s.lastStatus = status
	provider := config.Provider
	s.lastProvider = &provider
	s.lastCheck = now
	if status.State == StateConnected && status.PublicIP != "" {
		_, _ = s.db.Exec(ctx, `UPDATE vpn_configs SET server = ? WHERE id = ?`, status.PublicIP, config.ID)
	}
	return &ServiceStatus{Status: status, Provider: &provider, IsolationVerified: isolated}, nil
}

func decryptNullable(box *secretbox.Box, value sql.NullString) (string, error) {
	if !value.Valid || value.String == "" {
		return "", nil
	}
	if box == nil {
		return "", errors.New("secret box is not configured")
	}
	plaintext, err := box.Decrypt(value.String)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// Connect connects the active provider using a pasted config or server choice.
func (s *Service) Connect(ctx context.Context, serverID, country string) error {
	config, err := s.ActiveConfig(ctx)
	if err != nil {
		return err
	}
	if config == nil {
		return errors.New("No VPN provider is configured")
	}
	adapter, err := s.registry.GetOrError(config.Provider)
	if err != nil {
		return err
	}
	if connector, ok := adapter.(ConfigConnector); ok && s.secrets != nil {
		var configEnc sql.NullString
		if err := s.db.QueryRow(ctx, `SELECT config_enc FROM vpn_configs WHERE id = ?`, config.ID).Scan(&configEnc); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		wireGuardConfig, err := decryptNullable(s.secrets, configEnc)
		if err != nil {
			return err
		}
		if wireGuardConfig == "" {
			return errors.New("No WireGuard configuration saved. Paste one in Settings → VPN.")
		}
		scope := Scope(config.Scope)
		if scope == "" {
			scope = ScopeTorrent
		}
		if err := connector.ConnectWithConfig(ctx, wireGuardConfig, scope); err != nil {
			return err
		}
		s.Poll(ctx, true)
		return nil
	}
	servers, err := adapter.ListServers(ctx)
	if err != nil {
		return err
	}
	var selected *Server
	if serverID != "" {
		for i := range servers {
			if servers[i].ID == serverID {
				selected = &servers[i]
				break
			}
		}
	}
	if selected == nil && country != "" {
		for i := range servers {
			if equalFold(servers[i].Country, country) {
				selected = &servers[i]
				break
			}
		}
	}
	if selected == nil && len(servers) > 0 {
		selected = &servers[0]
	}
	if selected == nil {
		return errors.New("No VPN servers available")
	}
	if err := adapter.Connect(ctx, *selected); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE vpn_configs SET server = ?, country = ? WHERE id = ?`, selected.ID, selected.Country, config.ID); err != nil {
		return err
	}
	s.Poll(ctx, true)
	return nil
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// Disconnect disconnects the active provider.
func (s *Service) Disconnect(ctx context.Context) error {
	config, err := s.ActiveConfig(ctx)
	if err != nil {
		return err
	}
	if config == nil {
		return nil
	}
	adapter, err := s.registry.GetOrError(config.Provider)
	if err != nil {
		return err
	}
	if err := adapter.Disconnect(ctx); err != nil {
		return err
	}
	s.Poll(ctx, true)
	return nil
}

// TestLeak checks whether traffic is isolated behind a connected tunnel.
func (s *Service) TestLeak(ctx context.Context) (LeakResult, error) {
	config, err := s.ActiveConfig(ctx)
	if err != nil {
		return LeakResult{}, err
	}
	if config == nil {
		return LeakResult{Isolated: false, PublicIP: nil, Detail: "No VPN configured"}, nil
	}
	adapter, err := s.registry.GetOrError(config.Provider)
	if err != nil {
		return LeakResult{}, err
	}
	status, err := adapter.Status(ctx)
	if err != nil {
		return LeakResult{}, err
	}
	ip, err := adapter.PublicIP(ctx)
	if err != nil {
		return LeakResult{}, err
	}
	isolated := s.isolationVerified()
	detail := ""
	switch {
	case status.State != StateConnected:
		detail = "Tunnel is down - protected traffic must be blocked by the container network policy."
	case !isolated:
		detail = "Tunnel is up but the deployment does not report a network-isolated download container. Traffic protection cannot be verified."
	case ip == "":
		detail = "Tunnel is up but the exit IP could not be read."
	default:
		detail = fmt.Sprintf("Exit IP %s; download container has no route outside the tunnel.", ip)
	}
	var publicIP *string
	if ip != "" {
		value := ip
		publicIP = &value
	}
	return LeakResult{
		Isolated: isolated && status.State == StateConnected && ip != "",
		PublicIP: publicIP,
		Detail:   detail,
	}, nil
}

func providerName(provider *string) string {
	if provider != nil && *provider != "" {
		return *provider
	}
	return "unknown"
}

// Poll refreshes status and records disconnect transitions as activity and
// outbox events.
func (s *Service) Poll(ctx context.Context, force bool) {
	s.mu.Lock()
	before := s.lastStatus.State
	s.mu.Unlock()
	status, err := s.Status(ctx, force)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("VPN status poll failed", "err", err)
		}
		return
	}
	now := time.Now().UnixMilli()
	if before == StateConnected && status.State != StateConnected {
		if s.events != nil {
			s.events.Emit(ctx, "vpn.disconnected", map[string]any{"provider": providerName(status.Provider), "since": now})
		}
		label := "VPN"
		if status.Provider != nil && *status.Provider != "" {
			label = *status.Provider
		}
		_, _ = s.db.Exec(ctx,
			`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'error', 'vpn', ?, ?)`,
			ids.NewULID(), now, "VPN disconnected", fmt.Sprintf("%s is %s; protected downloads are paused", label, status.State))
	} else if before != StateConnected && status.State == StateConnected {
		if s.events != nil {
			payload := map[string]any{"provider": providerName(status.Provider)}
			if status.PublicIP != "" {
				payload["publicIp"] = status.PublicIP
			}
			s.events.Emit(ctx, "vpn.connected", payload)
		}
	}
}

// Start begins background status polling. It is a no-op when already started.
func (s *Service) Start() {
	s.mu.Lock()
	if s.stopCh != nil {
		s.mu.Unlock()
		return
	}
	stop := make(chan struct{})
	s.stopCh = stop
	s.mu.Unlock()
	go func() {
		s.Poll(context.Background(), false)
		ticker := time.NewTicker(time.Duration(s.pollMs) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.Poll(context.Background(), false)
			}
		}
	}()
}

// Stop halts background polling.
func (s *Service) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopCh != nil {
		close(s.stopCh)
		s.stopCh = nil
	}
}
