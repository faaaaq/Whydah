// Package embedded ports deploy/embedded supervisor and VPN helpers to Go.
package embedded

import (
	"fmt"
	"strconv"
	"strings"
)

// Engine uids reserved for embedded qBittorrent and SABnzbd.
const (
	QBTUID = 59991
	SABUID = 59992
)

// Identity is the resolved container process identity.
type Identity struct {
	AppUID int
	AppGID int
	QbtUID int
	SabUID int
}

func parseID(value string, fallback int, name string) (int, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fallback, nil
	}
	for _, char := range trimmed {
		if char < '0' || char > '9' {
			return 0, fmt.Errorf(`%s must be a positive integer (got "%s")`, name, trimmed)
		}
	}
	id, err := strconv.Atoi(trimmed)
	if err != nil || id < 1 || id > 65535 {
		return 0, fmt.Errorf("%s must be between 1 and 65535 (got %s)", name, trimmed)
	}
	return id, nil
}

// ResolveIdentity mirrors resolveIdentity in deploy/embedded/identity.mjs.
func ResolveIdentity(env map[string]string) (Identity, error) {
	appUID, err := parseID(env["PUID"], 1000, "PUID")
	if err != nil {
		return Identity{}, err
	}
	appGID, err := parseID(env["PGID"], 1000, "PGID")
	if err != nil {
		return Identity{}, err
	}
	if appUID == QBTUID || appUID == SABUID {
		return Identity{}, fmt.Errorf(
			"PUID %d collides with an embedded engine uid (%d=qBittorrent, %d=SABnzbd); choose another PUID",
			appUID, QBTUID, SABUID,
		)
	}
	return Identity{AppUID: appUID, AppGID: appGID, QbtUID: QBTUID, SabUID: SABUID}, nil
}
