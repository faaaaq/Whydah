// Package vpn ports packages/core/src/vpn: provider adapters, the VPN status
// service and managed port-forwarding.
package vpn

import "context"

// State is a VPN connection state.
type State string

// Connection states.
const (
	StateDisconnected State = "disconnected"
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateError        State = "error"
	StateReconnecting State = "reconnecting"
)

// Scope is the traffic scope of a VPN configuration.
type Scope string

// Traffic scopes.
const (
	ScopeTorrent    Scope = "torrent"
	ScopeUsenet     Scope = "usenet"
	ScopeBoth       Scope = "both"
	ScopeEverything Scope = "everything"
)

// Server is a VPN server returned by a provider.
type Server struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Country  string `json:"country"`
	City     string `json:"city,omitempty"`
	Hostname string `json:"hostname"`
	Owned    *bool  `json:"owned,omitempty"`
}

// Status is the provider-reported VPN status.
type Status struct {
	State          State   `json:"state"`
	Server         *Server `json:"server,omitempty"`
	PublicIP       string  `json:"publicIp,omitempty"`
	ConnectedSince *int64  `json:"connectedSince,omitempty"`
	LastError      string  `json:"lastError,omitempty"`
	Isolated       *bool   `json:"isolated,omitempty"`
}

// Config is an enabled row from vpn_configs.
type Config struct {
	ID       string
	Provider string
	Scope    string
	Enabled  bool
	Server   *string
	Country  *string
}

// Provider is a VPN provider adapter.
type Provider interface {
	ID() string
	Version() string
	Label() string
	Protocol() string
	ListServers(ctx context.Context) ([]Server, error)
	Connect(ctx context.Context, server Server) error
	Disconnect(ctx context.Context) error
	Status(ctx context.Context) (Status, error)
	PublicIP(ctx context.Context) (string, error)
}

// ConfigConnector is implemented by providers that accept a pasted tunnel
// configuration instead of picking a server.
type ConfigConnector interface {
	ConnectWithConfig(ctx context.Context, config string, scope Scope) error
}

// PortForwardResult is the result of requesting a forwarded port.
type PortForwardResult struct {
	Port         int    `json:"port"`
	ExpiresAt    int64  `json:"expiresAt"`
	InternalIPv4 string `json:"internalIpv4"`
}

// AzireForwarder is implemented by providers that support managed port
// forwarding through the embedded VPN control API.
type AzireForwarder interface {
	AzirePortForward(ctx context.Context, token, internalIPv4 string) (PortForwardResult, error)
}
