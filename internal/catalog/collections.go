package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/ids"
)

// CollectionRules filters library items for smart collections.
type CollectionRules struct {
	Kinds     []string `json:"kinds,omitempty"`
	YearFrom  *int     `json:"yearFrom,omitempty"`
	YearTo    *int     `json:"yearTo,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Genres    []string `json:"genres,omitempty"`
	Studios   []string `json:"studios,omitempty"`
	MinRating *float64 `json:"minRating,omitempty"`
	Monitored *bool    `json:"monitored,omitempty"`
}

// Collection mirrors the Node Collection view.
type Collection struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description *string          `json:"description"`
	Rules       *CollectionRules `json:"rules"`
	CreatedAt   int64            `json:"createdAt"`
	UpdatedAt   int64            `json:"updatedAt"`
	ItemCount   int              `json:"itemCount"`
	Posters     []string         `json:"posters"`
}

type collectionRow struct {
	id          string
	name        string
	description sql.NullString
	rulesJSON   sql.NullString
	createdAt   int64
	updatedAt   int64
}

func scanCollection(row interface{ Scan(...any) error }) (collectionRow, error) {
	var r collectionRow
	err := row.Scan(&r.id, &r.name, &r.description, &r.rulesJSON, &r.createdAt, &r.updatedAt)
	return r, err
}

func (r collectionRow) view() Collection {
	var rules *CollectionRules
	if r.rulesJSON.Valid && r.rulesJSON.String != "" {
		var parsed CollectionRules
		if err := json.Unmarshal([]byte(r.rulesJSON.String), &parsed); err == nil {
			rules = &parsed
		}
	}
	var description *string
	if r.description.Valid {
		v := r.description.String
		description = &v
	}
	return Collection{
		ID: r.id, Name: r.name, Description: description, Rules: rules,
		CreatedAt: r.createdAt, UpdatedAt: r.updatedAt, ItemCount: 0, Posters: []string{},
	}
}

func queryItemMaps(ctx context.Context, svc *Service, query string, args ...any) ([]map[string]any, error) {
	rows, err := svc.db.Query(ctx, query, args...)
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
			value := values[i]
			if bytes, ok := value.([]byte); ok {
				value = string(bytes)
			}
			row[column] = value
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, nil
}

func (s *Service) resolveCollection(ctx context.Context, row collectionRow) ([]map[string]any, error) {
	itemsByID := map[string]map[string]any{}
	var order []string
	add := func(item map[string]any) {
		id, _ := item["id"].(string)
		if _, exists := itemsByID[id]; !exists {
			order = append(order, id)
		}
		itemsByID[id] = item
	}
	manual, err := queryItemMaps(ctx, s, `SELECT i.* FROM collection_items c JOIN library_items i ON i.id = c.item_id WHERE c.collection_id = ? ORDER BY c.added_at DESC`, row.id)
	if err != nil {
		return nil, err
	}
	for _, item := range manual {
		add(item)
	}
	if row.rulesJSON.Valid && row.rulesJSON.String != "" {
		var rules CollectionRules
		if err := json.Unmarshal([]byte(row.rulesJSON.String), &rules); err != nil {
			rules = CollectionRules{}
		}
		where := []string{}
		params := []any{}
		if len(rules.Kinds) > 0 {
			placeholders := make([]string, len(rules.Kinds))
			for i, kind := range rules.Kinds {
				placeholders[i] = "?"
				params = append(params, kind)
			}
			where = append(where, `kind IN (`+strings.Join(placeholders, ",")+`)`)
		}
		if rules.YearFrom != nil {
			where = append(where, `year >= ?`)
			params = append(params, *rules.YearFrom)
		}
		if rules.YearTo != nil {
			where = append(where, `year <= ?`)
			params = append(params, *rules.YearTo)
		}
		if rules.Monitored != nil {
			where = append(where, `monitored = ?`)
			params = append(params, boolInt(*rules.Monitored))
		}
		for _, tag := range rules.Tags {
			where = append(where, `tags LIKE ?`)
			params = append(params, "%\""+tag+"\"%")
		}
		for _, genre := range rules.Genres {
			where = append(where, `genres LIKE ?`)
			params = append(params, "%\""+genre+"\"%")
		}
		for _, studio := range rules.Studios {
			where = append(where, `studios LIKE ?`)
			params = append(params, "%\""+studio+"\"%")
		}
		if rules.MinRating != nil {
			where = append(where, `rating >= ?`)
			params = append(params, *rules.MinRating)
		}
		clause := ""
		if len(where) > 0 {
			clause = "WHERE " + strings.Join(where, " AND ")
		}
		smart, err := queryItemMaps(ctx, s, `SELECT * FROM library_items `+clause+` ORDER BY sort_title`, params...)
		if err != nil {
			return nil, err
		}
		for _, item := range smart {
			add(item)
		}
	}
	out := make([]map[string]any, 0, len(order))
	for _, id := range order {
		out = append(out, itemsByID[id])
	}
	return out, nil
}

func collectionPosters(items []map[string]any) []string {
	out := []string{}
	for _, item := range items {
		raw, _ := item["images"].(string)
		if raw == "" {
			continue
		}
		var images []map[string]any
		if err := json.Unmarshal([]byte(raw), &images); err != nil {
			continue
		}
		for _, image := range images {
			if image["type"] == "poster" {
				if url, ok := image["url"].(string); ok && url != "" {
					out = append(out, url)
				}
				break
			}
		}
		if len(out) == 4 {
			break
		}
	}
	return out
}

// ListCollections returns all collections with resolved item counts/posters.
func (s *Service) ListCollections(ctx context.Context) ([]Collection, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, description, rules_json, created_at, updated_at FROM collections ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var collections []collectionRow
	for rows.Next() {
		row, err := scanCollection(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		collections = append(collections, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	out := []Collection{}
	for _, row := range collections {
		items, err := s.resolveCollection(ctx, row)
		if err != nil {
			return nil, err
		}
		view := row.view()
		view.ItemCount = len(items)
		view.Posters = collectionPosters(items)
		out = append(out, view)
	}
	return out, nil
}

// GetCollection returns a collection and its resolved raw item rows.
func (s *Service) GetCollection(ctx context.Context, id string) (Collection, []map[string]any, error) {
	row, err := scanCollection(s.db.QueryRow(ctx, `SELECT id, name, description, rules_json, created_at, updated_at FROM collections WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Collection{}, nil, apierr.NotFound("Collection")
	}
	if err != nil {
		return Collection{}, nil, err
	}
	items, err := s.resolveCollection(ctx, row)
	if err != nil {
		return Collection{}, nil, err
	}
	view := row.view()
	view.ItemCount = len(items)
	view.Posters = collectionPosters(items)
	return view, items, nil
}

// SaveCollectionInput is the save input.
type SaveCollectionInput struct {
	ID          *string
	Name        string
	Description *string
	Rules       *CollectionRules
}

// SaveCollection upserts a collection.
func (s *Service) SaveCollection(ctx context.Context, input SaveCollectionInput) (Collection, error) {
	if strings.TrimSpace(input.Name) == "" {
		return Collection{}, apierr.BadRequest("Collection name is required", nil)
	}
	id := ids.NewULID()
	if input.ID != nil && *input.ID != "" {
		id = *input.ID
	}
	var rulesJSON any
	if input.Rules != nil {
		encoded, _ := json.Marshal(input.Rules)
		rulesJSON = string(encoded)
	}
	var description any
	if input.Description != nil {
		description = *input.Description
	}
	now := time.Now().UnixMilli()
	if _, err := s.db.Exec(ctx,
		`INSERT INTO collections (id, name, description, rules_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, description = excluded.description, rules_json = excluded.rules_json, updated_at = excluded.updated_at`,
		id, strings.TrimSpace(input.Name), description, rulesJSON, now, now); err != nil {
		return Collection{}, err
	}
	row, err := scanCollection(s.db.QueryRow(ctx, `SELECT id, name, description, rules_json, created_at, updated_at FROM collections WHERE id = ?`, id))
	if err != nil {
		return Collection{}, err
	}
	items, err := s.resolveCollection(ctx, row)
	if err != nil {
		return Collection{}, err
	}
	view := row.view()
	view.ItemCount = len(items)
	return view, nil
}

// RemoveCollection deletes a collection and its memberships.
func (s *Service) RemoveCollection(ctx context.Context, id string) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM collection_items WHERE collection_id = ?`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM collections WHERE id = ?`, id)
	return err
}

// AddCollectionItems adds memberships, returning the number added.
func (s *Service) AddCollectionItems(ctx context.Context, id string, itemIDs []string) (int, error) {
	var existing string
	err := s.db.QueryRow(ctx, `SELECT id FROM collections WHERE id = ?`, id).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, apierr.NotFound("Collection")
	}
	if err != nil {
		return 0, err
	}
	seen := map[string]bool{}
	added := 0
	for _, itemID := range itemIDs {
		if seen[itemID] {
			continue
		}
		seen[itemID] = true
		var existingItem string
		err := s.db.QueryRow(ctx, `SELECT item_id FROM collection_items WHERE collection_id = ? AND item_id = ?`, id, itemID).Scan(&existingItem)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return added, err
		}
		if _, err := s.db.Exec(ctx, `INSERT INTO collection_items (collection_id, item_id, added_at) VALUES (?, ?, ?)`, id, itemID, time.Now().UnixMilli()); err != nil {
			return added, err
		}
		added++
	}
	if _, err := s.db.Exec(ctx, `UPDATE collections SET updated_at = ? WHERE id = ?`, time.Now().UnixMilli(), id); err != nil {
		return added, err
	}
	return added, nil
}

// RemoveCollectionItem removes a membership.
func (s *Service) RemoveCollectionItem(ctx context.Context, id, itemID string) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM collection_items WHERE collection_id = ? AND item_id = ?`, id, itemID); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `UPDATE collections SET updated_at = ? WHERE id = ?`, time.Now().UnixMilli(), id)
	return err
}

// CalendarEvent mirrors the Node CalendarEvent view.
type CalendarEvent struct {
	Kind         string  `json:"kind"`
	ItemID       string  `json:"itemId"`
	Title        string  `json:"title"`
	Date         int64   `json:"date"`
	Monitored    bool    `json:"monitored"`
	HasFile      bool    `json:"hasFile"`
	Poster       *string `json:"poster,omitempty"`
	Season       *int64  `json:"season,omitempty"`
	Episode      *int64  `json:"episode,omitempty"`
	EpisodeTitle *string `json:"episodeTitle,omitempty"`
	SeasonFinale *bool   `json:"seasonFinale,omitempty"`
	SeriesFinale *bool   `json:"seriesFinale,omitempty"`
	ReleaseType  *string `json:"releaseType,omitempty"`
	TimeKnown    bool    `json:"timeKnown"`
	Status       string  `json:"status"`
}

func posterOf(images sql.NullString) *string {
	if !images.Valid || images.String == "" {
		return nil
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(images.String), &list); err != nil {
		return nil
	}
	for _, image := range list {
		if image["type"] == "poster" {
			if url, ok := image["url"].(string); ok && url != "" {
				v := url
				return &v
			}
		}
	}
	return nil
}

var airingStatuses = []string{"returning series", "continuing", "in production", "running", "ongoing", "airing"}

func isStillAiring(status string) bool {
	value := strings.ToLower(strings.TrimSpace(status))
	if value == "" {
		return false
	}
	for _, candidate := range airingStatuses {
		if strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

func zonedWallTimeToUtc(dateMs int64, wallTime, timeZone string) *int64 {
	parts := strings.Split(strings.TrimSpace(wallTime), ":")
	if len(parts) != 2 {
		return nil
	}
	hours, err1 := parseSmallInt(parts[0])
	minutes, err2 := parseSmallInt(parts[1])
	if err1 != nil || err2 != nil || hours > 23 || minutes > 59 {
		return nil
	}
	location, err := time.LoadLocation(timeZone)
	if err != nil {
		return nil
	}
	date := time.UnixMilli(dateMs).UTC()
	wall := time.Date(date.Year(), date.Month(), date.Day(), hours, minutes, 0, 0, location)
	value := wall.UnixMilli()
	return &value
}

func parseSmallInt(value string) (int, error) {
	n := 0
	if value == "" {
		return 0, errors.New("empty")
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return 0, errors.New("digit")
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

// Calendar returns episode/movie release events in [from, to].
func (s *Service) Calendar(ctx context.Context, from, to int64, kinds []string, monitoredOnly bool) ([]CalendarEvent, error) {
	if len(kinds) == 0 {
		kinds = []string{"movie", "series", "anime"}
	}
	allowed := map[string]bool{}
	for _, kind := range kinds {
		allowed[kind] = true
	}
	type episodeRow struct {
		itemID  string
		airDate int64
		season  int64
		episode int64
		title   sql.NullString
		hasFile int64
	}
	episodeRows := []episodeRow{}
	rows, err := s.db.Query(ctx, `SELECT item_id, air_date, season_number, episode_number, title, has_file FROM episodes WHERE air_date BETWEEN ? AND ? ORDER BY air_date`, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var e episodeRow
		if err := rows.Scan(&e.itemID, &e.airDate, &e.season, &e.episode, &e.title, &e.hasFile); err != nil {
			rows.Close()
			return nil, err
		}
		episodeRows = append(episodeRows, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	type itemInfo struct {
		kind      string
		title     string
		status    string
		monitored int64
		images    sql.NullString
		airsTime  sql.NullString
		airsTz    sql.NullString
	}
	items := map[string]itemInfo{}
	seasonMax := map[string]int64{}
	seriesMax := map[string]int64{}
	var itemIDs []string
	seen := map[string]bool{}
	for _, e := range episodeRows {
		if !seen[e.itemID] {
			seen[e.itemID] = true
			itemIDs = append(itemIDs, e.itemID)
		}
	}
	if len(itemIDs) > 0 {
		placeholders := make([]string, len(itemIDs))
		args := make([]any, len(itemIDs))
		for i, id := range itemIDs {
			placeholders[i] = "?"
			args[i] = id
		}
		inClause := "(" + strings.Join(placeholders, ", ") + ")"
		itemRows, err := s.db.Query(ctx, `SELECT id, kind, title, status, monitored, images, airs_time, airs_timezone FROM library_items WHERE id IN `+inClause, args...)
		if err != nil {
			return nil, err
		}
		for itemRows.Next() {
			var id string
			var info itemInfo
			if err := itemRows.Scan(&id, &info.kind, &info.title, &info.status, &info.monitored, &info.images, &info.airsTime, &info.airsTz); err != nil {
				itemRows.Close()
				return nil, err
			}
			items[id] = info
		}
		if err := itemRows.Err(); err != nil {
			itemRows.Close()
			return nil, err
		}
		itemRows.Close()
		seasonRows, err := s.db.Query(ctx, `SELECT item_id, season_number, MAX(episode_number) FROM episodes WHERE item_id IN `+inClause+` GROUP BY item_id, season_number`, args...)
		if err != nil {
			return nil, err
		}
		for seasonRows.Next() {
			var itemID string
			var season, maxEpisode int64
			if err := seasonRows.Scan(&itemID, &season, &maxEpisode); err != nil {
				seasonRows.Close()
				return nil, err
			}
			seasonMax[itemID+":"+itoa(season)] = maxEpisode
			if season > 0 && season > seriesMax[itemID] {
				seriesMax[itemID] = season
			}
		}
		if err := seasonRows.Err(); err != nil {
			seasonRows.Close()
			return nil, err
		}
		seasonRows.Close()
	}

	events := []CalendarEvent{}
	posterCache := map[string]*string{}
	for _, e := range episodeRows {
		info, ok := items[e.itemID]
		if !ok || !allowed[info.kind] || (monitoredOnly && info.monitored == 0) {
			continue
		}
		seasonFinale := e.season > 0 && e.episode >= seasonMax[e.itemID+":"+itoa(e.season)]
		seriesFinale := seasonFinale && e.season == seriesMax[e.itemID] && !isStillAiring(info.status)
		raw := time.UnixMilli(e.airDate).UTC()
		hasExactTime := raw.Hour() != 0 || raw.Minute() != 0
		var scheduled *int64
		if !hasExactTime && info.airsTime.Valid && info.airsTime.String != "" && info.airsTz.Valid && info.airsTz.String != "" {
			scheduled = zonedWallTimeToUtc(e.airDate, info.airsTime.String, info.airsTz.String)
		}
		date := e.airDate
		if scheduled != nil {
			date = *scheduled
		}
		poster, cached := posterCache[e.itemID]
		if !cached {
			poster = posterOf(info.images)
			posterCache[e.itemID] = poster
		}
		var episodeTitle *string
		if e.title.Valid {
			v := e.title.String
			episodeTitle = &v
		}
		seasonValue, episodeValue := e.season, e.episode
		events = append(events, CalendarEvent{
			Kind: info.kind, ItemID: e.itemID, Title: info.title, Date: date,
			Monitored: info.monitored != 0, HasFile: e.hasFile != 0, Poster: poster,
			Season: &seasonValue, Episode: &episodeValue, EpisodeTitle: episodeTitle,
			SeasonFinale: &seasonFinale, SeriesFinale: &seriesFinale,
			TimeKnown: hasExactTime || scheduled != nil, Status: info.status,
		})
	}

	movieRows, err := s.db.Query(ctx,
		`SELECT i.id, i.title, i.status, i.monitored, i.images, i.theatrical_release_date, i.digital_release_date, i.physical_release_date,
			(SELECT COUNT(*) FROM media_files f WHERE f.item_id = i.id AND f.status != 'missing')
		 FROM library_items i
		 WHERE i.kind = 'movie' AND (? = 0 OR i.monitored = 1)
		   AND ((i.theatrical_release_date BETWEEN ? AND ?) OR (i.digital_release_date BETWEEN ? AND ?) OR (i.physical_release_date BETWEEN ? AND ?))`,
		boolInt(monitoredOnly), from, to, from, to, from, to)
	if err != nil {
		return nil, err
	}
	defer movieRows.Close()
	for movieRows.Next() {
		var id, title, status string
		var monitored int64
		var images sql.NullString
		var theatrical, digital, physical sql.NullInt64
		var fileCount int64
		if err := movieRows.Scan(&id, &title, &status, &monitored, &images, &theatrical, &digital, &physical, &fileCount); err != nil {
			return nil, err
		}
		if !allowed["movie"] {
			continue
		}
		dates := []struct {
			releaseType string
			value       sql.NullInt64
		}{{"theatrical", theatrical}, {"digital", digital}, {"physical", physical}}
		for _, entry := range dates {
			if !entry.value.Valid {
				continue
			}
			date := entry.value.Int64
			if date < from || date > to {
				continue
			}
			releaseType := entry.releaseType
			events = append(events, CalendarEvent{
				Kind: "movie", ItemID: id, Title: title, Date: date,
				Monitored: monitored != 0, HasFile: fileCount > 0, Poster: posterOf(images),
				ReleaseType: &releaseType, TimeKnown: false, Status: status,
			})
		}
	}
	if err := movieRows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Date != events[j].Date {
			return events[i].Date < events[j].Date
		}
		return events[i].Title < events[j].Title
	})
	return events, nil
}
