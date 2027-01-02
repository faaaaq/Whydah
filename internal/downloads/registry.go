package downloads

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
)

// Registry holds the configured download client adapters.
type Registry struct {
	*providers.Registry[Adapter]
	db      *db.Raw
	secrets *secretbox.Box
}

// NewRegistry creates an empty download client registry.
func NewRegistry(raw *db.Raw, secrets *secretbox.Box, logger *slog.Logger) *Registry {
	return &Registry{
		Registry: providers.NewRegistry[Adapter]("download", "1", logger),
		db:       raw,
		secrets:  secrets,
	}
}

func decryptSecret(box *secretbox.Box, value sql.NullString) (string, error) {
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

// Configure rebuilds the registry from enabled download_clients rows,
// mirroring configureDownloadClients in apps/server/src/container.ts.
func (r *Registry) Configure(ctx context.Context) error {
	rows, err := r.db.Query(ctx,
		`SELECT id, name, kind, engine, url, username, password_enc, api_key_enc, category FROM download_clients WHERE enabled = 1`)
	if err != nil {
		return err
	}
	type clientRow struct {
		id, name, kind, engine, url                string
		username, passwordEnc, apiKeyEnc, category sql.NullString
	}
	list := []clientRow{}
	for rows.Next() {
		var row clientRow
		if err := rows.Scan(&row.id, &row.name, &row.kind, &row.engine, &row.url, &row.username, &row.passwordEnc, &row.apiKeyEnc, &row.category); err != nil {
			rows.Close()
			return err
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range r.IDs() {
		r.Unregister(id)
	}
	for _, row := range list {
		password, err := decryptSecret(r.secrets, row.passwordEnc)
		if err != nil {
			return err
		}
		apiKey, err := decryptSecret(r.secrets, row.apiKeyEnc)
		if err != nil {
			return err
		}
		var adapter Adapter
		switch row.engine {
		case "qbittorrent":
			adapter = NewQbittorrentAdapter(QbittorrentOptions{ID: row.id, Label: row.name, URL: row.url, Username: row.username.String, Password: password})
		case "transmission":
			adapter = NewTransmissionAdapter(TransmissionOptions{ID: row.id, Label: row.name, URL: row.url, Username: row.username.String, Password: password})
		case "nzbget":
			adapter = NewNzbgetAdapter(NzbgetOptions{ID: row.id, Label: row.name, URL: row.url, Username: row.username.String, Password: password, Category: row.category.String})
		case "sabnzbd":
			adapter = NewSabnzbdAdapter(SabnzbdOptions{ID: row.id, Label: row.name, URL: row.url, APIKey: apiKey, Category: row.category.String})
		}
		if adapter != nil {
			if err := r.Register(adapter); err != nil {
				return err
			}
		}
	}
	return nil
}

// DB exposes the raw database for callers that configure the registry.
func (r *Registry) DB() *db.Raw { return r.db }
