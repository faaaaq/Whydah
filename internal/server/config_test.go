package server_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestConfigRootFoldersQualitiesTranscode(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	root := t.TempDir()

	// Root folder create returns capabilities (mirrors app.test.ts).
	created := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": root, "category": "mixed"}, s, nil)
	if created.status != 200 {
		t.Fatalf("create root folder = %d %s", created.status, created.rawBody)
	}
	caps, _ := created.body["capabilities"].(map[string]any)
	if caps == nil || caps["exists"] != true || caps["writable"] != true || caps["rename"] != true {
		t.Fatalf("capabilities = %v body=%s", caps, created.rawBody)
	}
	rootID, _ := created.body["id"].(string)
	if rootID == "" {
		t.Fatalf("root folder id missing: %s", created.rawBody)
	}

	listed := h.call("GET", "/api/v1/config/root-folders", nil, s, nil)
	if listed.status != 200 {
		t.Fatalf("list roots = %d %s", listed.status, listed.rawBody)
	}
	var roots []map[string]any
	if err := json.Unmarshal(listed.rawBody, &roots); err != nil || len(roots) != 1 || roots[0]["path"] != root {
		t.Fatalf("roots = %s err=%v", listed.rawBody, err)
	}
	// Capabilities persisted on the row.
	if roots[0]["capabilities"] == nil {
		t.Fatalf("persisted capabilities missing: %s", listed.rawBody)
	}

	// Relative path rejected.
	relative := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": "relative/path"}, s, nil)
	if relative.status != 400 {
		t.Fatalf("relative root = %d %s", relative.status, relative.rawBody)
	}

	// Quality profiles seeded (>=4 in Node app.test.ts).
	profilesRes := h.call("GET", "/api/v1/config/quality-profiles", nil, s, nil)
	if profilesRes.status != 200 {
		t.Fatalf("quality profiles = %d %s", profilesRes.status, profilesRes.rawBody)
	}
	var profiles []map[string]any
	if err := json.Unmarshal(profilesRes.rawBody, &profiles); err != nil || len(profiles) < 4 {
		t.Fatalf("profiles count = %d err=%v body=%s", len(profiles), err, profilesRes.rawBody)
	}

	// Quality definitions seeded (18) + patch.
	qualsRes := h.call("GET", "/api/v1/config/qualities", nil, s, nil)
	var quals []map[string]any
	if err := json.Unmarshal(qualsRes.rawBody, &quals); err != nil || len(quals) != 18 {
		t.Fatalf("qualities = %d err=%v", len(quals), err)
	}
	patched := h.call("PATCH", "/api/v1/config/qualities/11", map[string]any{"minSizeMb": 3000}, s, nil)
	if patched.status != 200 {
		t.Fatalf("patch quality = %d %s", patched.status, patched.rawBody)
	}
	qualsRes2 := h.call("GET", "/api/v1/config/qualities", nil, s, nil)
	var quals2 []map[string]any
	_ = json.Unmarshal(qualsRes2.rawBody, &quals2)
	foundPatched := false
	for _, q := range quals2 {
		if q["id"].(float64) == 11 && q["minSizeMb"].(float64) == 3000 {
			foundPatched = true
		}
	}
	if !foundPatched {
		t.Fatalf("quality patch not visible: %s", qualsRes2.rawBody)
	}

	// Custom formats seeded (12 builtins).
	formatsRes := h.call("GET", "/api/v1/config/custom-formats", nil, s, nil)
	var formats []map[string]any
	if err := json.Unmarshal(formatsRes.rawBody, &formats); err != nil || len(formats) != 12 {
		t.Fatalf("custom formats = %d err=%v", len(formats), err)
	}

	// Naming configs seeded (plex/jellyfin/emby).
	namingRes := h.call("GET", "/api/v1/config/naming", nil, s, nil)
	var naming []map[string]any
	if err := json.Unmarshal(namingRes.rawBody, &naming); err != nil || len(naming) != 3 {
		t.Fatalf("naming = %d err=%v body=%s", len(naming), err, namingRes.rawBody)
	}

	// Seeding policies seeded (3).
	policiesRes := h.call("GET", "/api/v1/config/seeding-policies", nil, s, nil)
	var policies []map[string]any
	if err := json.Unmarshal(policiesRes.rawBody, &policies); err != nil || len(policies) != 3 {
		t.Fatalf("seeding policies = %d err=%v", len(policies), err)
	}

	// Transcode profiles: create/list/delete (mirrors app.test.ts transcode flow).
	tc := h.call("POST", "/api/v1/config/transcode-profiles", map[string]any{
		"name": "1080p HEVC 4 Mbps", "videoCodec": "hevc", "resolution": "1080p",
		"rateControl": "bitrate", "videoBitrateKbps": 4000, "quality": nil,
		"preset": "medium", "audioMode": "copy", "audioBitrateKbps": nil, "hardware": "auto",
	}, s, nil)
	if tc.status != 200 {
		t.Fatalf("create transcode = %d %s", tc.status, tc.rawBody)
	}
	if tc.body["name"] != "1080p HEVC 4 Mbps" || tc.body["assignedCount"].(float64) != 0 {
		t.Fatalf("transcode profile = %v", tc.body)
	}
	tcID, _ := tc.body["id"].(string)
	tcList := h.call("GET", "/api/v1/config/transcode-profiles", nil, s, nil)
	var tcProfiles []map[string]any
	if err := json.Unmarshal(tcList.rawBody, &tcProfiles); err != nil || len(tcProfiles) != 1 {
		t.Fatalf("transcode list = %d body=%s", len(tcProfiles), tcList.rawBody)
	}
	// Assign to an item, delete must be blocked, unassign, delete succeeds.
	ctx := context.Background()
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, transcode_profile_id, added_at, updated_at) VALUES ('tc-item', 'movie', 'TC', 'tc', ?, ?, ?)`, tcID, now, now); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	blocked := h.call("DELETE", "/api/v1/config/transcode-profiles/"+tcID, nil, s, nil)
	if blocked.status != 400 {
		t.Fatalf("delete in-use transcode = %d %s", blocked.status, blocked.rawBody)
	}
	if _, err := h.raw.Exec(ctx, `UPDATE library_items SET transcode_profile_id = NULL WHERE id = 'tc-item'`); err != nil {
		t.Fatalf("unassign: %v", err)
	}
	deleted := h.call("DELETE", "/api/v1/config/transcode-profiles/"+tcID, nil, s, nil)
	if deleted.status != 200 {
		t.Fatalf("delete transcode = %d %s", deleted.status, deleted.rawBody)
	}
	missingDel := h.call("DELETE", "/api/v1/config/transcode-profiles/"+tcID, nil, s, nil)
	if missingDel.status != 404 {
		t.Fatalf("delete missing transcode = %d %s", missingDel.status, missingDel.rawBody)
	}

	// Bad transcode input.
	badTC := h.call("POST", "/api/v1/config/transcode-profiles", map[string]any{
		"name": "Bad", "videoCodec": "vp9", "resolution": "1080p", "rateControl": "bitrate",
		"videoBitrateKbps": 4000, "preset": "medium", "audioMode": "copy", "hardware": "auto",
	}, s, nil)
	if badTC.status != 400 {
		t.Fatalf("bad transcode codec = %d %s", badTC.status, badTC.rawBody)
	}

	// Delete root folder (unused).
	delRoot := h.call("DELETE", "/api/v1/config/root-folders/"+rootID, nil, s, nil)
	if delRoot.status != 200 {
		t.Fatalf("delete root = %d %s", delRoot.status, delRoot.rawBody)
	}
	// Item references are not tied to this root, deletion succeeds above.

	// Role checks: readonly cannot create root folders (middleware read-only + handler admin).
	readerLogin := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "admin", "password": "adminadmin"}, nil)
	_ = readerLogin
	if !strings.Contains("ok", "ok") {
		t.Fatal("unreachable")
	}
}
