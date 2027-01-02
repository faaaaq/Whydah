package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/ids"
)

// queryMaps runs a query and returns rows as column-name maps, mirroring the
// Node raw driver returning plain row objects.
func (s *Server) queryMaps(ctx context.Context, query string, args ...any) ([]map[string]any, error) {
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(columns))
		for i, column := range columns {
			row[column] = normalizeDBValue(values[i])
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeDBValue(value any) any {
	switch v := value.(type) {
	case []byte:
		return string(v)
	case nil:
		return nil
	default:
		return v
	}
}

func parseJSONField(value any) any {
	str, ok := value.(string)
	if !ok || str == "" {
		return nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(str), &parsed); err != nil {
		return nil
	}
	return parsed
}

const jobColumns = `id, type, category, priority, status, attempts, max_attempts, run_at, started_at, finished_at, heartbeat_at, progress, error, result, payload, dedupe_key, acknowledged_at`

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return validationError("limit", "Invalid input: expected number")
		}
		limit = parsed
	}
	var rows []map[string]any
	var err error
	if status := r.URL.Query().Get("status"); status != "" {
		rows, err = s.queryMaps(r.Context(),
			`SELECT `+jobColumns+` FROM jobs WHERE status = ? ORDER BY CASE status WHEN 'running' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END, priority DESC, run_at DESC LIMIT ?`, status, limit)
	} else {
		rows, err = s.queryMaps(r.Context(),
			`SELECT `+jobColumns+` FROM jobs WHERE status IN ('queued','running') OR (status = 'failed' AND acknowledged_at IS NULL) ORDER BY CASE status WHEN 'running' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END, priority DESC, run_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		return err
	}
	stats, err := s.jobsStats(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"stats": stats, "jobs": rows})
	return nil
}

func (s *Server) handleActivityFeed(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	ctx := r.Context()
	active, err := s.queryMaps(ctx,
		`SELECT id, type, category, priority, status, attempts, max_attempts, run_at, started_at, finished_at, progress, error, dedupe_key
		 FROM jobs WHERE status IN ('queued','running')
		 ORDER BY CASE status WHEN 'running' THEN 0 ELSE 1 END, priority DESC, run_at ASC LIMIT 20`)
	if err != nil {
		return err
	}
	routine := []string{"downloads.refresh", "seeding.check", "vpn.health", "announcements.poll", "scan.reconcile", "maintenance.cleanup"}
	args := make([]any, len(routine))
	placeholders := make([]string, len(routine))
	for i, name := range routine {
		args[i] = name
		placeholders[i] = "?"
	}
	recentJobs, err := s.queryMaps(ctx,
		`SELECT id, type, category, priority, status, attempts, max_attempts, run_at, started_at, finished_at, progress, error, dedupe_key
		 FROM jobs WHERE status IN ('completed','failed','cancelled') AND type NOT IN (`+strings.Join(placeholders, ",")+`)
		 ORDER BY COALESCE(finished_at, started_at, run_at) DESC LIMIT 10`, args...)
	if err != nil {
		return err
	}
	activity, err := s.queryMaps(ctx, `SELECT * FROM activity ORDER BY at DESC LIMIT 10`)
	if err != nil {
		return err
	}
	stats, err := s.jobsStats(ctx)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stats": stats, "active": active, "recentJobs": recentJobs,
		"activity": activity, "now": time.Now().UnixMilli(),
	})
	return nil
}

func (s *Server) handleEnqueueJob(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	jobType, err := requireString(body, "type", 1, 0)
	if err != nil {
		return err
	}
	var payloadJSON any
	if raw, ok := body["payload"]; ok && raw != nil {
		encoded, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		payloadJSON = string(encoded)
	}
	id := ids.NewULID()
	now := time.Now().UnixMilli()
	// Category "user" priority 8 mirrors CATEGORY_PRIORITY.user. The Go jobs
	// engine is not ported yet, so jobs are recorded as queued rows.
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO jobs (id, type, category, priority, status, dedupe_key, payload, attempts, max_attempts, timeout_ms, resources, run_at)
		 VALUES (?, ?, 'user', 8, 'queued', ?, ?, 0, 3, 300000, '[]', ?)`,
		id, jobType, nil, payloadJSON, now); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Server) handleAcknowledgeJobs(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if raw, ok := body["ids"]; ok && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return validationError("ids", "Invalid input: expected array")
		}
		if len(list) > 0 {
			placeholders := make([]string, len(list))
			args := []any{now}
			for i, value := range list {
				str, ok := value.(string)
				if !ok {
					return validationError("ids", "Invalid input: expected string")
				}
				placeholders[i] = "?"
				args = append(args, str)
			}
			if _, err := s.db.Exec(r.Context(),
				`UPDATE jobs SET acknowledged_at = ? WHERE status = 'failed' AND acknowledged_at IS NULL AND id IN (`+strings.Join(placeholders, ",")+`)`, args...); err != nil {
				return err
			}
		}
	} else {
		if _, err := s.db.Exec(r.Context(), `UPDATE jobs SET acknowledged_at = ? WHERE status = 'failed' AND acknowledged_at IS NULL`, now); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	id := r.PathValue("id")
	if s.jobsEngine != nil {
		cancelled, err := s.jobsEngine.Cancel(r.Context(), id)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": cancelled})
		return nil
	}
	// Fallback when no engine is configured: cancel queued/running rows directly.
	result, err := s.db.Exec(r.Context(),
		`UPDATE jobs SET status = 'cancelled', finished_at = ?, error = 'Cancelled by user' WHERE id = ? AND status IN ('queued','running')`,
		time.Now().UnixMilli(), id)
	if err != nil {
		return err
	}
	affected, _ := result.RowsAffected()
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": affected > 0})
	return nil
}

func (s *Server) handleMetadataHealth(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	var n, expired sql.NullInt64
	err := s.db.QueryRow(r.Context(),
		`SELECT COUNT(*) AS n, COALESCE(SUM(CASE WHEN expires_at < ? THEN 1 ELSE 0 END), 0) AS expired FROM metadata_cache`,
		time.Now().UnixMilli()).Scan(&n, &expired)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	providers := []any{}
	if s.metadataService() != nil {
		providers = anySlice(s.metadataService().Health())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"providers": providers,
		"cache":     map[string]any{"entries": n.Int64, "expired": expired.Int64},
	})
	return nil
}

func anySlice[T any](items []T) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	ctx := r.Context()
	now := time.Now().UnixMilli()
	episodeSelect := `
		SELECT e.id, e.item_id, i.title AS series, e.season_number, e.episode_number, e.title AS episode_title, e.has_file, e.air_date
		FROM episodes e JOIN library_items i ON i.id = e.item_id
		WHERE e.air_date IS NOT NULL AND e.air_date`
	recentMovies, err := s.queryMaps(ctx, `SELECT id, title, year, images, added_at FROM library_items WHERE kind = 'movie' ORDER BY added_at DESC LIMIT 8`)
	if err != nil {
		return err
	}
	for _, movie := range recentMovies {
		movie["images"] = parseJSONField(movie["images"])
		if movie["images"] == nil {
			movie["images"] = []any{}
		}
	}
	upcomingEpisodes, err := s.queryMaps(ctx, episodeSelect+` >= ? ORDER BY e.air_date ASC LIMIT 8`, now)
	if err != nil {
		return err
	}
	pastEpisodes, err := s.queryMaps(ctx, episodeSelect+` < ? ORDER BY e.air_date DESC LIMIT 8`, now)
	if err != nil {
		return err
	}
	downloads, err := s.queryMaps(ctx, `SELECT id, title, kind, size, downloaded, speed, status, info FROM downloads WHERE status IN ('downloading','queued','stalled','moving') ORDER BY last_update_at DESC LIMIT 8`)
	if err != nil {
		return err
	}
	for _, download := range downloads {
		download["info"] = parseJSONField(download["info"])
	}
	wanted, err := s.queryMaps(ctx,
		`SELECT e.item_id, i.title AS series, i.kind, COUNT(*) AS missing FROM episodes e JOIN library_items i ON i.id = e.item_id
		 WHERE e.monitored = 1 AND e.has_file = 0 AND i.monitored = 1
		 GROUP BY e.item_id, i.title, i.kind ORDER BY missing DESC LIMIT 8`)
	if err != nil {
		return err
	}
	activity, err := s.queryMaps(ctx, `SELECT * FROM activity ORDER BY at DESC LIMIT 12`)
	if err != nil {
		return err
	}
	grabs, err := s.queryMaps(ctx, `SELECT * FROM grabs ORDER BY added_at DESC LIMIT 6`)
	if err != nil {
		return err
	}
	stats, err := s.jobsStats(ctx)
	if err != nil {
		return err
	}
	vpnStatus, err := s.vpnStatus(ctx, false)
	if err != nil {
		return err
	}
	indexerRows, err := s.queryMaps(ctx, `SELECT id, name, health, enabled FROM indexers ORDER BY name`)
	if err != nil {
		return err
	}
	for _, indexer := range indexerRows {
		indexer["health"] = parseJSONField(indexer["health"])
	}
	counts, err := s.queryMaps(ctx, `SELECT kind, COUNT(*) AS n FROM library_items GROUP BY kind`)
	if err != nil {
		return err
	}
	recentEpisodes := append(append([]map[string]any{}, pastEpisodes...), upcomingEpisodes...)
	sort.SliceStable(recentEpisodes, func(i, j int) bool {
		ai, _ := recentEpisodes[i]["air_date"].(int64)
		aj, _ := recentEpisodes[j]["air_date"].(int64)
		di := ai - now
		if di < 0 {
			di = -di
		}
		dj := aj - now
		if dj < 0 {
			dj = -dj
		}
		if di != dj {
			return di < dj
		}
		return ai < aj
	})
	if len(recentEpisodes) > 8 {
		recentEpisodes = recentEpisodes[:8]
	}
	sort.SliceStable(recentEpisodes, func(i, j int) bool {
		ai, _ := recentEpisodes[i]["air_date"].(int64)
		aj, _ := recentEpisodes[j]["air_date"].(int64)
		if ai != aj {
			return ai < aj
		}
		si, _ := recentEpisodes[i]["series"].(string)
		sj, _ := recentEpisodes[j]["series"].(string)
		return si < sj
	})
	libraryCounts := map[string]int64{"movie": 0, "series": 0, "anime": 0}
	for _, row := range counts {
		kind, _ := row["kind"].(string)
		if n, ok := row["n"].(int64); ok {
			libraryCounts[kind] = n
		}
	}
	var storage any
	if s.storageSvc != nil {
		if overview, overviewErr := s.storageSvc.Overview(ctx); overviewErr == nil {
			storage = overview
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"counts":         libraryCounts,
		"recentMovies":   recentMovies,
		"recentEpisodes": recentEpisodes,
		"downloads":      downloads,
		"wanted":         wanted,
		"storage":        storage,
		"activity":       activity,
		"grabs":          grabs,
		"jobs":           stats,
		"vpn":            vpnStatus,
		"indexers":       indexerRows,
		"now":            now,
	})
	return nil
}

func (s *Server) storageOverview(ctx context.Context) map[string]any {
	roots := []map[string]any{}
	rows, err := s.queryMaps(ctx, `SELECT id, path, category, free_space_min_gb, quota_gb FROM root_folders ORDER BY path`)
	if err == nil {
		for _, row := range rows {
			var quota any
			if value, ok := row["quota_gb"]; ok && value != nil {
				if f, ok := value.(float64); ok {
					quota = f * 1024 * 1024 * 1024
				} else if i, ok := value.(int64); ok {
					quota = float64(i) * 1024 * 1024 * 1024
				}
			}
			roots = append(roots, map[string]any{
				"id": row["id"], "path": row["path"], "category": row["category"],
				"totalBytes": nil, "freeBytes": nil, "usedBytes": nil,
				"libraryBytes": int64(0), "quotaBytes": quota, "belowMinimum": false,
			})
		}
	}
	return map[string]any{
		"roots": roots, "byKind": []any{}, "byQuality": []any{}, "totalLibraryBytes": int64(0),
	}
}

// --- seeding policy evaluation (seeding/evaluate) ---

type seedCondition struct {
	Metric string  `json:"metric"`
	Value  float64 `json:"value"`
}

type seedConditions struct {
	Logic string          `json:"logic"`
	Items []seedCondition `json:"items"`
}

type policyMatch struct {
	Categories []string `json:"categories"`
	Trackers   []string `json:"trackers"`
	InfoHashes []string `json:"infoHashes"`
}

func (s *Server) handleSeedingEvaluate(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	if _, err := requireString(body, "infoHash", 0, 0); err != nil {
		return err
	}
	ratioValue, err := requiredNumber(body, "ratio")
	if err != nil {
		return err
	}
	hoursValue, err := requiredNumber(body, "seedingTimeHours")
	if err != nil {
		return err
	}
	uploaded := float64(0)
	if parsed, err := optionalInt(body, "uploadedBytes", -1<<30, 1<<62); err != nil {
		return err
	} else if parsed != nil {
		uploaded = float64(*parsed)
	}
	if raw, ok := body["uploadedBytes"]; ok {
		if f, err := numberValue(raw); err == nil {
			uploaded = f
		}
	}
	isPrivateValue, err := requiredBool(body, "isPrivate")
	if err != nil {
		return err
	}
	category := ""
	if value, err := nullableStringField(body, "category"); err != nil {
		return err
	} else if value != nil {
		category = *value
	}
	var trackerHosts []string
	if raw, ok := body["trackerHosts"]; ok && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return validationError("trackerHosts", "Invalid input: expected array")
		}
		for _, entry := range list {
			if str, ok := entry.(string); ok {
				trackerHosts = append(trackerHosts, str)
			}
		}
	}

	policies, err := s.catalogService().SeedingPolicies(r.Context())
	if err != nil {
		return err
	}
	type candidate struct {
		policy      int
		specificity int
	}
	var best *candidate
	bestPolicyIndex := -1
	for i, policy := range policies {
		applies, specificity := policyApplies(policy, isPrivateValue, category, trackerHosts, paramString(body, "infoHash"))
		if !applies {
			continue
		}
		if best == nil || policy.Priority > best.policy || (policy.Priority == best.policy && specificity > best.specificity) {
			best = &candidate{policy: policy.Priority, specificity: specificity}
			bestPolicyIndex = i
		}
	}
	if bestPolicyIndex < 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"policy": nil, "satisfied": false,
			"reason": "No seeding policy applies; torrent is left alone", "conditions": []any{},
		})
		return nil
	}
	policy := policies[bestPolicyIndex]
	policyView := map[string]any{
		"id": policy.ID, "name": policy.Name, "enabled": policy.Enabled,
		"appliesTo": policy.AppliesTo, "match": rawJSONOrNil(policy.Match),
		"conditions": rawJSONOrNil(policy.Conditions), "action": policy.Action, "priority": policy.Priority,
	}
	if len(policy.Conditions) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"policy": policyView, "satisfied": true,
			"reason":     fmt.Sprintf("Policy %q has no conditions; applies immediately", policy.Name),
			"conditions": []any{},
		})
		return nil
	}
	var conditions seedConditions
	if err := json.Unmarshal(policy.Conditions, &conditions); err != nil || len(conditions.Items) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"policy": policyView, "satisfied": true,
			"reason":     fmt.Sprintf("Policy %q has no conditions; applies immediately", policy.Name),
			"conditions": []any{},
		})
		return nil
	}
	current := func(metric string) float64 {
		switch metric {
		case "ratio":
			return ratioValue
		case "time":
			return hoursValue
		case "uploaded":
			return uploaded
		default:
			return 0
		}
	}
	results := []map[string]any{}
	// "all" starts true; "any" starts false. Node uses every/some respectively.
	satisfied := conditions.Logic != "any"
	for _, item := range conditions.Items {
		cur := current(item.Metric)
		met := cur >= item.Value
		if conditions.Logic == "any" {
			if met {
				satisfied = true
			}
		} else if !met {
			satisfied = false
		}
		results = append(results, map[string]any{
			"condition": map[string]any{"metric": item.Metric, "value": item.Value},
			"met":       met,
			"current":   cur,
		})
	}
	var reason string
	if satisfied {
		reason = fmt.Sprintf("Policy %q satisfied: %s", policy.Name, describeConditions(results))
	} else {
		reason = fmt.Sprintf("Policy %q not yet satisfied (%s): %s", policy.Name, strings.ToUpper(conditions.Logic), describeConditions(results))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"policy": policyView, "satisfied": satisfied, "reason": reason, "conditions": results,
	})
	return nil
}

func describeConditions(results []map[string]any) string {
	parts := make([]string, len(results))
	for i, result := range results {
		condition, _ := result["condition"].(map[string]any)
		metric, _ := condition["metric"].(string)
		value, _ := condition["value"].(float64)
		cur, _ := result["current"].(float64)
		comparison := "<"
		if met, _ := result["met"].(bool); met {
			comparison = "≥"
		}
		parts[i] = fmt.Sprintf("%s %s %s", metric, formatMetricValue(metric, cur), comparison+" "+formatMetricValue(metric, value))
		_ = parts
		parts[i] = fmt.Sprintf("%s %s %s %s", metric, formatMetricValue(metric, cur), comparison, formatMetricValue(metric, value))
	}
	return strings.Join(parts, ", ")
}

func formatMetricValue(metric string, value float64) string {
	switch metric {
	case "ratio":
		return strconv.FormatFloat(value, 'f', 2, 64)
	case "time":
		return strconv.FormatFloat(value, 'f', 1, 64) + "h"
	case "uploaded":
		return strconv.FormatFloat(value/(1024*1024*1024), 'f', 2, 64) + " GiB"
	default:
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
}

func policyApplies(policy catalog.SeedingPolicy, isPrivate bool, category string, trackerHosts []string, infoHash string) (bool, int) {
	if !policy.Enabled {
		return false, 0
	}
	var match policyMatch
	if len(policy.Match) > 0 {
		_ = json.Unmarshal(policy.Match, &match)
	}
	contains := func(list []string, value string) bool {
		for _, item := range list {
			if item == value {
				return true
			}
		}
		return false
	}
	switch policy.AppliesTo {
	case "any":
		return true, 0
	case "public":
		return !isPrivate, 1
	case "private":
		return isPrivate, 1
	case "category":
		return category != "" && contains(match.Categories, category), 2
	case "tracker":
		for _, host := range trackerHosts {
			for _, tracked := range match.Trackers {
				if strings.Contains(host, tracked) {
					return true, 2
				}
			}
		}
		return false, 2
	case "torrent":
		return contains(match.InfoHashes, infoHash), 2
	default:
		return false, 0
	}
}

func rawJSONOrNil(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	return parsed
}

func requiredNumber(body map[string]any, field string) (float64, error) {
	raw, ok := body[field]
	if !ok {
		return 0, validationError(field, "Invalid input: expected number, received undefined")
	}
	return numberValue(raw)
}

func numberValue(raw any) (float64, error) {
	switch v := raw.(type) {
	case float64:
		return v, nil
	case json.Number:
		return strconv.ParseFloat(v.String(), 64)
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	default:
		return 0, validationError("", "Invalid input: expected number")
	}
}

func requiredBool(body map[string]any, field string) (bool, error) {
	raw, ok := body[field]
	if !ok {
		return false, validationError(field, "Invalid input: expected boolean, received undefined")
	}
	value, ok := raw.(bool)
	if !ok {
		return false, validationError(field, "Invalid input: expected boolean")
	}
	return value, nil
}

var _ = apierr.BadRequest
var _ = auth.RoleUser
