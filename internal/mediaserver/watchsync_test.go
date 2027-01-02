package mediaserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/faaaaq/whydah/internal/testutil"
)

func TestSyncWatchedStateEmby(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	var playedID string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/Items" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Items": []map[string]any{
					{"Id": "99", "ProviderIds": map[string]any{"Tmdb": "500"}},
				},
			})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/Users/tu/PlayedItems/99" {
			playedID = "99"
			w.WriteHeader(200)
			return
		}
		http.NotFound(w, r)
	}))
	defer target.Close()
	if _, err := raw.Exec(ctx,
		`INSERT INTO media_server_connections (id, provider, name, url, enabled, share_watched, created_at)
		 VALUES ('source', 'emby', 'Source', 'http://source', 1, 1, 1), ('target', 'emby', 'Target', ?, 1, 0, 1)`, target.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, tmdb_id, added_at, updated_at)
		 VALUES ('movie-1', 'movie', 'Movie', 'movie', 'released', 1, 500, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO users (id, username, password_hash, role, disabled, created_at) VALUES ('user-1', 'alice', 'x', 'user', 0, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO user_media_identities (id, user_id, connection_id, provider, provider_user_id, username, created_at)
		 VALUES ('ident-1', 'user-1', 'target', 'emby', 'tu', 'alice', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO watch_history (id, connection_id, provider_user, user_id, item_id, provider_item_id, watched_at, completed, state, last_seen_at)
		 VALUES ('w1', 'source', 'alice', 'user-1', 'movie-1', 'alice:1', 1000, 1, 'completed', 1000)`); err != nil {
		t.Fatal(err)
	}
	service := NewService(Options{DB: raw})
	result, err := service.SyncWatchedState(ctx)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if result.Synced != 1 || result.Failed != 0 || playedID != "99" {
		t.Fatalf("result = %+v playedID=%q", result, playedID)
	}
	var status, targetItemID string
	if err := raw.QueryRow(ctx, `SELECT status, target_item_id FROM watch_sync_log WHERE watch_id = 'w1'`).Scan(&status, &targetItemID); err != nil {
		t.Fatal(err)
	}
	if status != "ok" || targetItemID != "99" {
		t.Fatalf("log = %s %s", status, targetItemID)
	}
	// A second pass skips already-synced rows.
	second, err := service.SyncWatchedState(ctx)
	if err != nil || second.Synced != 0 || second.Skipped != 1 {
		t.Fatalf("second = %+v err=%v", second, err)
	}
}
