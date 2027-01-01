package metadata

import (
	"context"
	"testing"

	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/testutil"
)

func TestConfigureProvidersDecryptsKeysAndUsesEnvFallback(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	box, err := secretbox.New([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	encrypted, err := box.EncryptString("tmdb-db-key")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if _, err := raw.Exec(context.Background(),
		`INSERT INTO metadata_providers (id, kind, name, enabled, priority) VALUES ('p-tmdb', 'tmdb', 'TMDB', 1, 10), ('p-tvdb', 'tvdb', 'TheTVDB', 1, 20)`); err != nil {
		t.Fatalf("seed providers: %v", err)
	}
	if _, err := raw.Exec(context.Background(), `UPDATE metadata_providers SET api_key_enc = ? WHERE kind = 'tmdb'`, encrypted); err != nil {
		t.Fatalf("update: %v", err)
	}
	t.Setenv("WHYDAH_TMDB_KEY", "")
	t.Setenv("WHYDAH_TVDB_KEY", "tvdb-env-key")

	registry := providers.NewRegistry[Provider]("metadata", "1", nil)
	service := NewService(Options{DB: raw, Registry: registry})
	if err := service.ConfigureProviders(context.Background(), box); err != nil {
		t.Fatalf("configure providers: %v", err)
	}
	if got := registry.IDs(); len(got) != 2 || got[0] != "tmdb" || got[1] != "tvdb" {
		t.Fatalf("registered ids = %v", got)
	}
	tmdb, _ := registry.TryGet("tmdb")
	if provider, ok := tmdb.(*TMDBProvider); !ok || provider.APIKey != "tmdb-db-key" {
		t.Fatalf("tmdb provider = %#v", tmdb)
	}
	tvdb, _ := registry.TryGet("tvdb")
	if provider, ok := tvdb.(*TVDBProvider); !ok || provider.APIKey != "tvdb-env-key" {
		t.Fatalf("tvdb provider = %#v", tvdb)
	}
	configs, err := service.loadProviderConfigs(context.Background())
	if err != nil {
		t.Fatalf("load configs: %v", err)
	}
	if len(configs) != 2 || configs[0].ID != "tmdb" || configs[0].Priority != 10 || !configs[0].Enabled || configs[1].ID != "tvdb" {
		t.Fatalf("configs = %+v", configs)
	}
	// Reconfiguring without a tvdb key removes the tvdb adapter.
	t.Setenv("WHYDAH_TVDB_KEY", "")
	if err := service.ConfigureProviders(context.Background(), box); err != nil {
		t.Fatalf("reconfigure: %v", err)
	}
	if got := registry.IDs(); len(got) != 1 || got[0] != "tmdb" {
		t.Fatalf("ids after reconfigure = %v", got)
	}
}
