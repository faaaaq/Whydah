package server

import (
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
)

const playbackSelect = `
  SELECT w.id, w.provider_user, u.username, w.state, w.position_ms, w.duration_ms, w.last_seen_at, w.watched_at,
         c.name AS connection_name, li.id AS item_id, li.title, li.kind, li.images,
         COALESCE(e.season_number, w.season_number) AS season_number,
         COALESCE(e.episode_number, w.episode_number) AS episode_number,
         e.title AS episode_title, w.session_json
  FROM watch_history w
  JOIN library_items li ON li.id = w.item_id
  LEFT JOIN episodes e ON e.id = w.episode_id
  LEFT JOIN users u ON u.id = w.user_id
  LEFT JOIN media_server_connections c ON c.id = w.connection_id
`

type playbackRow struct {
	ID             string
	ProviderUser   sql.NullString
	Username       sql.NullString
	State          string
	PositionMs     sql.NullInt64
	DurationMs     sql.NullInt64
	LastSeenAt     sql.NullInt64
	WatchedAt      sql.NullInt64
	ConnectionName sql.NullString
	ItemID         string
	Title          string
	Kind           string
	Images         sql.NullString
	SeasonNumber   sql.NullInt64
	EpisodeNumber  sql.NullInt64
	EpisodeTitle   sql.NullString
	SessionJSON    sql.NullString
}

func posterFromImages(images sql.NullString) any {
	if !images.Valid || images.String == "" {
		return nil
	}
	var list []struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	}
	if err := json.Unmarshal([]byte(images.String), &list); err != nil {
		return nil
	}
	for _, image := range list {
		if image.Type == "poster" {
			return image.URL
		}
	}
	return nil
}

func parseNullableJSON(columns sql.NullString) any {
	if !columns.Valid || columns.String == "" {
		return nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(columns.String), &parsed); err != nil {
		return nil
	}
	return parsed
}

func nullableIntAny(value sql.NullInt64) any {
	if !value.Valid {
		return nil
	}
	return value.Int64
}

func nullableStringAny(value sql.NullString) any {
	if !value.Valid {
		return nil
	}
	return value.String
}

func mapPlaybackRow(row playbackRow) map[string]any {
	user := "Unknown"
	if row.Username.Valid {
		user = row.Username.String
	} else if row.ProviderUser.Valid {
		user = row.ProviderUser.String
	}
	lastSeenAt := row.WatchedAt.Int64
	if row.LastSeenAt.Valid {
		lastSeenAt = row.LastSeenAt.Int64
	}
	return map[string]any{
		"id":            row.ID,
		"user":          user,
		"state":         row.State,
		"positionMs":    nullableIntAny(row.PositionMs),
		"durationMs":    nullableIntAny(row.DurationMs),
		"lastSeenAt":    lastSeenAt,
		"watchedAt":     row.WatchedAt.Int64,
		"connection":    nullableStringAny(row.ConnectionName),
		"itemId":        row.ItemID,
		"title":         row.Title,
		"kind":          row.Kind,
		"poster":        posterFromImages(row.Images),
		"seasonNumber":  nullableIntAny(row.SeasonNumber),
		"episodeNumber": nullableIntAny(row.EpisodeNumber),
		"episodeTitle":  nullableStringAny(row.EpisodeTitle),
		"session":       parseNullableJSON(row.SessionJSON),
	}
}

func (s *Server) queryPlaybackRows(r *http.Request, query string, args ...any) ([]playbackRow, error) {
	rows, err := s.db.Query(r.Context(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []playbackRow{}
	for rows.Next() {
		var row playbackRow
		if err := rows.Scan(
			&row.ID, &row.ProviderUser, &row.Username, &row.State, &row.PositionMs, &row.DurationMs,
			&row.LastSeenAt, &row.WatchedAt, &row.ConnectionName, &row.ItemID, &row.Title, &row.Kind,
			&row.Images, &row.SeasonNumber, &row.EpisodeNumber, &row.EpisodeTitle, &row.SessionJSON,
		); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Server) requirePlaybackEnabled() error {
	if !s.modules.IsEnabled("playback") {
		return apierr.BadRequest("Playback tracking is disabled in this deployment", nil)
	}
	return nil
}

func parsePlaybackLimit(r *http.Request) (int, error) {
	values, present := r.URL.Query()["limit"]
	if !present {
		return 100, nil
	}
	raw := ""
	if len(values) > 0 {
		raw = values[0]
	}
	if raw == "" {
		return 0, validationError("limit", "Too small: expected number to be >=1")
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, validationError("limit", "Invalid input: expected number, received NaN")
	}
	if parsed < 1 {
		return 0, validationError("limit", "Too small: expected number to be >=1")
	}
	if parsed > 500 {
		return 0, validationError("limit", "Too big: expected number to be <=500")
	}
	return int(parsed), nil
}

func (s *Server) handleListPlayback(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requirePlaybackEnabled(); err != nil {
		return err
	}
	limit, err := parsePlaybackLimit(r)
	if err != nil {
		return err
	}
	var userArg any
	if values, present := r.URL.Query()["user"]; present {
		value := ""
		if len(values) > 0 {
			value = values[0]
		}
		userArg = value
	}
	now := time.Now().UnixMilli()
	rows, err := s.db.Query(r.Context(), playbackSelect+`
		WHERE w.completed = 0 AND w.state IN ('playing','paused') AND COALESCE(w.last_seen_at, w.watched_at) > ?
		ORDER BY w.last_seen_at DESC`, now-10*60_000)
	if err != nil {
		return err
	}
	nowPlaying := []map[string]any{}
	for rows.Next() {
		var row playbackRow
		if err := rows.Scan(
			&row.ID, &row.ProviderUser, &row.Username, &row.State, &row.PositionMs, &row.DurationMs,
			&row.LastSeenAt, &row.WatchedAt, &row.ConnectionName, &row.ItemID, &row.Title, &row.Kind,
			&row.Images, &row.SeasonNumber, &row.EpisodeNumber, &row.EpisodeTitle, &row.SessionJSON,
		); err != nil {
			rows.Close()
			return err
		}
		nowPlaying = append(nowPlaying, mapPlaybackRow(row))
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	recent, err := s.queryPlaybackRows(r, playbackSelect+`
		WHERE w.completed = 1 AND (? IS NULL OR u.username = ? OR w.provider_user = ?)
		ORDER BY w.watched_at DESC LIMIT ?`, userArg, userArg, userArg, limit)
	if err != nil {
		return err
	}
	recentMaps := make([]map[string]any, 0, len(recent))
	for _, row := range recent {
		recentMaps = append(recentMaps, mapPlaybackRow(row))
	}

	userQuery := `SELECT COALESCE(u.username, w.provider_user, 'Unknown') AS name, COUNT(*) AS plays, MAX(w.watched_at) AS last_at
		FROM watch_history w LEFT JOIN users u ON u.id = w.user_id
		WHERE w.completed = 1`
	userArgs := []any{}
	if userArg != nil {
		userQuery += " AND (u.username = ? OR w.provider_user = ?)"
		userArgs = append(userArgs, userArg, userArg)
	}
	userQuery += ` GROUP BY COALESCE(u.username, w.provider_user, 'Unknown') ORDER BY plays DESC`
	userRows, err := s.db.Query(r.Context(), userQuery, userArgs...)
	if err != nil {
		return err
	}
	users := []map[string]any{}
	for userRows.Next() {
		var name string
		var plays int64
		var lastAt sql.NullInt64
		if err := userRows.Scan(&name, &plays, &lastAt); err != nil {
			userRows.Close()
			return err
		}
		users = append(users, map[string]any{"name": name, "plays": plays, "lastAt": lastAt.Int64})
	}
	if err := userRows.Err(); err != nil {
		userRows.Close()
		return err
	}
	userRows.Close()
	writeJSON(w, http.StatusOK, map[string]any{
		"nowPlaying": nowPlaying, "recent": recentMaps, "users": users, "now": now,
	})
	return nil
}

func parsePlaybackDays(r *http.Request) (*int, error) {
	values, present := r.URL.Query()["days"]
	if !present {
		return nil, nil
	}
	raw := ""
	if len(values) > 0 {
		raw = values[0]
	}
	if raw == "" {
		return nil, validationError("days", "Too small: expected number to be >=1")
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, validationError("days", "Invalid input: expected number, received NaN")
	}
	if parsed != math.Trunc(parsed) {
		return nil, validationError("days", "Invalid input: expected int, received number")
	}
	if parsed < 1 {
		return nil, validationError("days", "Too small: expected number to be >=1")
	}
	if parsed > 3650 {
		return nil, validationError("days", "Too big: expected number to be <=3650")
	}
	value := int(parsed)
	return &value, nil
}

func jsRound(value float64) float64 {
	return math.Floor(value + 0.5)
}

func (s *Server) handlePlaybackStats(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requirePlaybackEnabled(); err != nil {
		return err
	}
	days, err := parsePlaybackDays(r)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	since := int64(0)
	if days != nil {
		since = now - int64(*days)*86_400_000
	}
	rows, err := s.db.Query(r.Context(), `SELECT w.watched_at, w.duration_ms,
		(SELECT ma.duration_ms FROM media_files mf JOIN media_analysis ma ON ma.id = mf.analysis_id
		 WHERE mf.status != 'missing' AND (mf.episode_id = w.episode_id OR (w.episode_id IS NULL AND mf.item_id = w.item_id))
		 ORDER BY mf.size DESC LIMIT 1) AS file_duration,
		li.runtime_ms, li.id AS item_id, li.title, li.kind, li.images,
		COALESCE(u.username, w.provider_user, 'Unknown') AS username
		FROM watch_history w
		JOIN library_items li ON li.id = w.item_id
		LEFT JOIN episodes e ON e.id = w.episode_id
		LEFT JOIN users u ON u.id = w.user_id
		WHERE w.completed = 1 AND w.watched_at >= ?
		ORDER BY w.watched_at DESC`, since)
	if err != nil {
		return err
	}
	type statsRow struct {
		watchedAt    int64
		durationMs   sql.NullInt64
		fileDuration sql.NullInt64
		runtimeMs    sql.NullInt64
		itemID       string
		title        string
		kind         string
		images       sql.NullString
		username     string
	}
	list := []statsRow{}
	for rows.Next() {
		var row statsRow
		if err := rows.Scan(&row.watchedAt, &row.durationMs, &row.fileDuration, &row.runtimeMs,
			&row.itemID, &row.title, &row.kind, &row.images, &row.username); err != nil {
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

	totalsPlays := 0
	totalsMinutes := 0.0
	withDuration := 0
	type dailyEntry struct {
		date    string
		plays   int
		minutes float64
	}
	daily := map[string]*dailyEntry{}
	type userEntry struct {
		name    string
		plays   int
		minutes float64
		titles  map[string]bool
		lastAt  int64
	}
	users := map[string]*userEntry{}
	type libraryEntry struct {
		kind    string
		plays   int
		minutes float64
	}
	libraries := map[string]*libraryEntry{}
	type itemEntry struct {
		itemID  string
		title   string
		kind    string
		poster  any
		plays   int
		minutes float64
		lastAt  int64
	}
	items := map[string]*itemEntry{}
	firstPlay := now
	for _, row := range list {
		if row.watchedAt < firstPlay {
			firstPlay = row.watchedAt
		}
		duration := int64(0)
		switch {
		case row.durationMs.Valid:
			duration = row.durationMs.Int64
		case row.fileDuration.Valid:
			duration = row.fileDuration.Int64
		case row.runtimeMs.Valid:
			duration = row.runtimeMs.Int64
		}
		minutes := 0.0
		if duration > 0 {
			minutes = float64(duration) / 60_000
		}
		at := row.watchedAt
		totalsPlays++
		totalsMinutes += minutes
		if duration > 0 {
			withDuration++
		}
		date := time.UnixMilli(at).UTC().Format("2006-01-02")
		day := daily[date]
		if day == nil {
			day = &dailyEntry{date: date}
			daily[date] = day
		}
		day.plays++
		day.minutes += minutes
		user := users[row.username]
		if user == nil {
			user = &userEntry{name: row.username, titles: map[string]bool{}}
			users[row.username] = user
		}
		user.plays++
		user.minutes += minutes
		user.titles[row.itemID] = true
		if at > user.lastAt {
			user.lastAt = at
		}
		library := libraries[row.kind]
		if library == nil {
			library = &libraryEntry{kind: row.kind}
			libraries[row.kind] = library
		}
		library.plays++
		library.minutes += minutes
		poster := posterFromImages(row.images)
		item := items[row.itemID]
		if item == nil {
			item = &itemEntry{itemID: row.itemID, title: row.title, kind: row.kind, poster: poster}
			items[row.itemID] = item
		}
		item.plays++
		item.minutes += minutes
		if at > item.lastAt {
			item.lastAt = at
		}
	}
	durationCoverage := int64(0)
	if totalsPlays > 0 {
		durationCoverage = int64(jsRound(float64(withDuration) / float64(totalsPlays) * 100))
	}
	chartStart := firstPlay
	if days != nil {
		chartStart = since
	}
	minimumChartStart := now - 365*86_400_000
	if chartStart < minimumChartStart {
		chartStart = minimumChartStart
	}
	chartFrom := time.UnixMilli(chartStart).UTC().Format("2006-01-02")
	startTime := time.UnixMilli(chartStart).UTC()
	dayCursor := time.Date(startTime.Year(), startTime.Month(), startTime.Day(), 0, 0, 0, 0, time.UTC)
	nowTime := time.UnixMilli(now).UTC()
	endCursor := time.Date(nowTime.Year(), nowTime.Month(), nowTime.Day(), 0, 0, 0, 0, time.UTC)
	for !dayCursor.After(endCursor) {
		key := dayCursor.Format("2006-01-02")
		if daily[key] == nil {
			daily[key] = &dailyEntry{date: key}
		}
		dayCursor = dayCursor.AddDate(0, 0, 1)
	}
	dailyOut := []map[string]any{}
	for date, entry := range daily {
		if date < chartFrom {
			continue
		}
		dailyOut = append(dailyOut, map[string]any{"date": entry.date, "plays": entry.plays, "minutes": int64(jsRound(entry.minutes))})
	}
	sort.SliceStable(dailyOut, func(i, j int) bool { return dailyOut[i]["date"].(string) < dailyOut[j]["date"].(string) })
	type userOut struct {
		name    string
		plays   int
		minutes int64
		titles  int
		lastAt  int64
	}
	usersList := make([]userOut, 0, len(users))
	for _, entry := range users {
		usersList = append(usersList, userOut{name: entry.name, plays: entry.plays, minutes: int64(jsRound(entry.minutes)), titles: len(entry.titles), lastAt: entry.lastAt})
	}
	sort.SliceStable(usersList, func(i, j int) bool {
		if usersList[i].minutes != usersList[j].minutes {
			return usersList[i].minutes > usersList[j].minutes
		}
		return usersList[i].plays > usersList[j].plays
	})
	usersOut := make([]map[string]any, 0, len(usersList))
	for _, entry := range usersList {
		usersOut = append(usersOut, map[string]any{"name": entry.name, "plays": entry.plays, "minutes": entry.minutes, "titles": entry.titles, "lastAt": entry.lastAt})
	}
	librariesList := []*libraryEntry{}
	for _, entry := range libraries {
		librariesList = append(librariesList, entry)
	}
	sort.SliceStable(librariesList, func(i, j int) bool { return librariesList[i].plays > librariesList[j].plays })
	librariesOut := make([]map[string]any, 0, len(librariesList))
	for _, entry := range librariesList {
		librariesOut = append(librariesOut, map[string]any{"kind": entry.kind, "plays": entry.plays, "minutes": int64(jsRound(entry.minutes))})
	}
	itemsList := []*itemEntry{}
	for _, entry := range items {
		itemsList = append(itemsList, entry)
	}
	sort.SliceStable(itemsList, func(i, j int) bool {
		if itemsList[i].plays != itemsList[j].plays {
			return itemsList[i].plays > itemsList[j].plays
		}
		return itemsList[i].minutes > itemsList[j].minutes
	})
	if len(itemsList) > 20 {
		itemsList = itemsList[:20]
	}
	topOut := make([]map[string]any, 0, len(itemsList))
	for _, entry := range itemsList {
		topOut = append(topOut, map[string]any{
			"itemId": entry.itemID, "title": entry.title, "kind": entry.kind, "poster": entry.poster,
			"plays": entry.plays, "minutes": int64(jsRound(entry.minutes)), "lastAt": entry.lastAt,
		})
	}
	var rangeDays any
	if days != nil {
		rangeDays = *days
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"rangeDays": rangeDays,
		"totals": map[string]any{
			"plays": totalsPlays, "minutes": int64(jsRound(totalsMinutes)),
			"users": len(users), "titles": len(items), "durationCoverage": durationCoverage,
		},
		"daily":     dailyOut,
		"users":     usersOut,
		"libraries": librariesOut,
		"top":       topOut,
	})
	return nil
}

func (s *Server) handleLibraryPlayback(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requirePlaybackEnabled(); err != nil {
		return err
	}
	rows, err := s.queryPlaybackRows(r, playbackSelect+` WHERE w.item_id = ? AND w.completed = 1 ORDER BY w.watched_at DESC LIMIT 500`, r.PathValue("id"))
	if err != nil {
		return err
	}
	type watcher struct {
		user     string
		plays    int
		lastAt   int64
		episodes int
	}
	order := []string{}
	byUser := map[string]*watcher{}
	for _, row := range rows {
		user := "Unknown"
		if row.Username.Valid {
			user = row.Username.String
		} else if row.ProviderUser.Valid {
			user = row.ProviderUser.String
		}
		entry := byUser[user]
		if entry == nil {
			entry = &watcher{user: user}
			byUser[user] = entry
			order = append(order, user)
		}
		entry.plays++
		if row.EpisodeNumber.Valid {
			entry.episodes++
		}
		if row.WatchedAt.Int64 > entry.lastAt {
			entry.lastAt = row.WatchedAt.Int64
		}
	}
	watchers := make([]*watcher, 0, len(order))
	for _, name := range order {
		watchers = append(watchers, byUser[name])
	}
	sort.SliceStable(watchers, func(i, j int) bool { return watchers[i].lastAt > watchers[j].lastAt })
	out := make([]map[string]any, 0, len(watchers))
	for _, entry := range watchers {
		out = append(out, map[string]any{"user": entry.user, "plays": entry.plays, "lastAt": entry.lastAt, "episodes": entry.episodes})
	}
	writeJSON(w, http.StatusOK, map[string]any{"watchers": out})
	return nil
}
