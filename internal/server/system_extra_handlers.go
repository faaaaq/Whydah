package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/storage"
)

func queryDefaultInt(r *http.Request, field string, fallback int) (int, error) {
	values, present := r.URL.Query()[field]
	if !present {
		return fallback, nil
	}
	raw := ""
	if len(values) > 0 {
		raw = values[0]
	}
	parsed := 0.0
	if raw != "" {
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return 0, validationError(field, "Invalid input: expected number, received NaN")
		}
		parsed = value
	}
	return int(parsed), nil
}

func numberInt64(value any) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		parsed, _ := v.Int64()
		return parsed
	case []byte:
		parsed, _ := strconv.ParseInt(string(v), 10, 64)
		return parsed
	case string:
		parsed, _ := strconv.ParseInt(v, 10, 64)
		return parsed
	default:
		return 0
	}
}

func (s *Server) handleActivityList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	limit, err := queryDefaultInt(r, "limit", 100)
	if err != nil {
		return err
	}
	category := r.URL.Query().Get("category")
	level := r.URL.Query().Get("level")
	where := []string{}
	args := []any{}
	if category != "" {
		where = append(where, "a.category = ?")
		args = append(args, category)
	}
	if level != "" {
		where = append(where, "a.level = ?")
		args = append(args, level)
	}
	query := `SELECT a.*, i.kind AS item_kind FROM activity a LEFT JOIN library_items i ON i.id = a.item_id`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY a.at DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.queryMaps(r.Context(), query, args...)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

func (s *Server) handleActivityTrace(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	grabID := r.PathValue("grabId")
	response := map[string]any{}
	grabRows, err := s.queryMaps(r.Context(), `SELECT * FROM grabs WHERE id = ? LIMIT 1`, grabID)
	if err != nil {
		return err
	}
	if len(grabRows) > 0 {
		response["grab"] = grabRows[0]
		if decisionID, ok := grabRows[0]["decision_id"].(string); ok && decisionID != "" {
			decisionRows, err := s.queryMaps(r.Context(), `SELECT * FROM release_decisions WHERE id = ? LIMIT 1`, decisionID)
			if err != nil {
				return err
			}
			if len(decisionRows) > 0 {
				response["decision"] = decisionRows[0]
			}
		}
	}
	downloadRows, err := s.queryMaps(r.Context(), `SELECT * FROM downloads WHERE grab_id = ? LIMIT 1`, grabID)
	if err != nil {
		return err
	}
	if len(downloadRows) > 0 {
		response["download"] = downloadRows[0]
	}
	activityRows, err := s.queryMaps(r.Context(), `SELECT * FROM activity WHERE grab_id = ? ORDER BY at`, grabID)
	if err != nil {
		return err
	}
	response["activity"] = activityRows
	writeJSON(w, http.StatusOK, response)
	return nil
}

func (s *Server) handleDecisions(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	limit, err := queryDefaultInt(r, "limit", 50)
	if err != nil {
		return err
	}
	itemID := r.URL.Query().Get("itemId")
	query := `SELECT * FROM release_decisions`
	args := []any{}
	if itemID != "" {
		query += ` WHERE item_id = ?`
		args = append(args, itemID)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.queryMaps(r.Context(), query, args...)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		release := parseJSONField(row["release"])
		reasons := parseJSONField(row["reasons"])
		if reasons == nil {
			reasons = []any{}
		}
		row["release"] = release
		row["reasons"] = reasons
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleSystemStorage(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	roots, err := s.catalogService().RootFolders(r.Context())
	if err != nil {
		return err
	}
	usageRows, err := s.queryMaps(r.Context(),
		`SELECT item_id, SUM(size) AS bytes, COUNT(*) AS files FROM media_files
		 WHERE item_id IS NOT NULL AND status != 'missing' GROUP BY item_id`)
	if err != nil {
		return err
	}
	kindById := map[string]string{}
	kindRows, err := s.queryMaps(r.Context(), `SELECT id, kind FROM library_items`)
	if err != nil {
		return err
	}
	for _, row := range kindRows {
		id, _ := row["id"].(string)
		kind, _ := row["kind"].(string)
		kindById[id] = kind
	}
	type kindTotal struct {
		kind  string
		bytes int64
		files int64
	}
	kindOrder := []string{}
	kindTotals := map[string]*kindTotal{}
	type usageEntry struct {
		itemID string
		bytes  int64
		files  int64
	}
	usage := make([]usageEntry, 0, len(usageRows))
	var totalLibraryBytes int64
	for _, row := range usageRows {
		itemID, _ := row["item_id"].(string)
		kind, ok := kindById[itemID]
		if !ok {
			continue
		}
		bytesValue := numberInt64(row["bytes"])
		filesValue := numberInt64(row["files"])
		usage = append(usage, usageEntry{itemID: itemID, bytes: bytesValue, files: filesValue})
		totalLibraryBytes += bytesValue
		entry := kindTotals[kind]
		if entry == nil {
			entry = &kindTotal{kind: kind}
			kindTotals[kind] = entry
			kindOrder = append(kindOrder, kind)
		}
		entry.bytes += bytesValue
		entry.files += filesValue
	}
	byKind := make([]map[string]any, 0, len(kindOrder))
	for _, kind := range kindOrder {
		entry := kindTotals[kind]
		byKind = append(byKind, map[string]any{"kind": entry.kind, "bytes": entry.bytes, "files": entry.files})
	}
	filesystems := make([]map[string]any, 0, len(roots))
	for _, root := range roots {
		total, free, err := storage.Statfs(root.Path)
		if err != nil {
			filesystems = append(filesystems, map[string]any{"root": root.Path, "error": err.Error()})
			continue
		}
		totalValue := int64(total)
		freeValue := int64(free)
		filesystems = append(filesystems, map[string]any{
			"root": root.Path, "totalBytes": totalValue, "freeBytes": freeValue, "usedBytes": totalValue - freeValue,
		})
	}
	sortedUsage := append([]usageEntry{}, usage...)
	sort.SliceStable(sortedUsage, func(i, j int) bool { return sortedUsage[i].bytes > sortedUsage[j].bytes })
	if len(sortedUsage) > 10 {
		sortedUsage = sortedUsage[:10]
	}
	largest := make([]map[string]any, 0, len(sortedUsage))
	for _, entry := range sortedUsage {
		largest = append(largest, map[string]any{"item_id": entry.itemID, "bytes": entry.bytes})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"roots": roots, "filesystems": filesystems, "byKind": byKind,
		"totalLibraryBytes": totalLibraryBytes, "largestItems": largest,
	})
	return nil
}

func (s *Server) handleSystemScanList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	status := r.URL.Query().Get("status")
	limit, err := queryDefaultInt(r, "limit", 200)
	if err != nil {
		return err
	}
	query := `SELECT id, path, size, status, parsed_title, parsed_season, parsed_episode, parsed_absolute, item_id, last_seen_at FROM media_files`
	args := []any{}
	if status != "" {
		query += ` WHERE status = ?`
		args = append(args, status)
	}
	query += ` ORDER BY last_seen_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.queryMaps(r.Context(), query, args...)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

func (s *Server) handleSystemScanStart(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rootFolderID, err := requireString(body, "rootFolderId", 0, 0)
	if err != nil {
		return err
	}
	roots, err := s.catalogService().RootFolders(r.Context())
	if err != nil {
		return err
	}
	var rootPath, rootCategory string
	found := false
	for _, root := range roots {
		if root.ID == rootFolderID {
			rootPath, rootCategory = root.Path, root.Category
			found = true
			break
		}
	}
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Root folder not found"})
		return nil
	}
	kind := "series"
	if rootCategory == "movies" {
		kind = "movie"
	} else if rootCategory == "anime" {
		kind = "anime"
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "scan.library", Category: "user",
		Payload: map[string]any{"rootFolderId": rootFolderID, "path": rootPath, "kind": kind},
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobValue})
	return nil
}

func (s *Server) handleSystemAnalyze(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	mediaFileID := r.PathValue("mediaFileId")
	var path string
	err := s.db.QueryRow(r.Context(), `SELECT path FROM media_files WHERE id = ?`, mediaFileID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "File not found"})
		return nil
	}
	if err != nil {
		return err
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "media.analyze", Category: "user",
		Payload: map[string]any{"path": path, "mediaFileId": mediaFileID},
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobValue})
	return nil
}

func (s *Server) handleSystemPurgeTitles(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	mediaFileID := r.PathValue("mediaFileId")
	var path string
	var itemID sql.NullString
	err := s.db.QueryRow(r.Context(), `SELECT path, item_id FROM media_files WHERE id = ?`, mediaFileID).Scan(&path, &itemID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "File not found"})
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.HasSuffix(strings.ToLower(path), ".mkv") {
		writeJSON(w, http.StatusOK, map[string]any{"jobId": nil, "queued": false, "files": 0})
		return nil
	}
	payload := map[string]any{"paths": []string{path}, "source": "manual"}
	if itemID.Valid && itemID.String != "" {
		payload["itemId"] = itemID.String
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "media.clean_titles", Category: "user", Payload: payload,
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobValue, "queued": jobID != "", "files": 1})
	return nil
}

func parseNullableJSONString(value sql.NullString) any {
	if !value.Valid || strings.TrimSpace(value.String) == "" {
		return nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(value.String), &parsed); err == nil {
		return parsed
	}
	return nil
}

func arrayOrEmpty(value any) any {
	if value == nil {
		return []any{}
	}
	return value
}

func resolutionFromDimensionsPort(width, height int) int {
	if width >= 3000 || height >= 2000 {
		return 2160
	}
	if width >= 1800 || height >= 1000 {
		return 1080
	}
	if width >= 1200 || height >= 700 {
		return 720
	}
	if width != 0 || height != 0 {
		return 480
	}
	return 0
}

func (s *Server) lookupAnalysis(r *http.Request, path string) (map[string]any, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	identity := map[string]any{
		"path": path, "size": info.Size(), "mtime": info.ModTime().UnixMilli(), "dev": "", "inode": "",
	}
	var analyzerVersion, videoRaw, audioRaw, subtitlesRaw, container, hdrRaw, audioLanguagesRaw, audioConfidence sql.NullString
	var rowSize, rowMtime, durationMs, bitrate, analyzedAt sql.NullInt64
	err = s.db.QueryRow(r.Context(),
		`SELECT analyzer_version, size, mtime, video, audio, subtitles, container, duration_ms, bitrate, hdr, audio_languages, audio_language_confidence, analyzed_at
		 FROM media_analysis WHERE path = ? ORDER BY analyzed_at DESC LIMIT 1`, path).
		Scan(&analyzerVersion, &rowSize, &rowMtime, &videoRaw, &audioRaw, &subtitlesRaw, &container, &durationMs, &bitrate, &hdrRaw, &audioLanguagesRaw, &audioConfidence, &analyzedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{"cached": nil, "identity": identity, "reason": "miss"}, nil
	}
	if err != nil {
		return nil, err
	}
	if !rowSize.Valid || rowSize.Int64 != info.Size() || !rowMtime.Valid || rowMtime.Int64 != info.ModTime().UnixMilli() {
		return map[string]any{"cached": nil, "identity": identity, "reason": "changed"}, nil
	}
	video := map[string]any{}
	if raw := parseNullableJSONString(videoRaw); raw != nil {
		if parsed, ok := raw.(map[string]any); ok {
			video = parsed
		}
	}
	width := 0
	height := 0
	if value, ok := video["width"].(float64); ok {
		width = int(value)
	}
	if value, ok := video["height"].(float64); ok {
		height = int(value)
	}
	videoCodec := any(nil)
	if value, present := video["codec"]; present {
		videoCodec = value
	}
	frameRate := any(nil)
	if value, present := video["frameRate"]; present {
		frameRate = value
	}
	bitDepth := any(nil)
	if value, present := video["bitDepth"]; present {
		bitDepth = value
	}
	var widthValue any = nil
	if _, present := video["width"]; present {
		widthValue = video["width"]
	}
	var heightValue any = nil
	if _, present := video["height"]; present {
		heightValue = video["height"]
	}
	confidence := "unknown"
	if audioConfidence.Valid && audioConfidence.String != "" {
		confidence = audioConfidence.String
	}
	var durationValue any
	if durationMs.Valid {
		durationValue = durationMs.Int64
	}
	var bitrateValue any
	if bitrate.Valid {
		bitrateValue = bitrate.Int64
	}
	cached := map[string]any{
		"videoCodec": videoCodec, "width": widthValue, "height": heightValue,
		"resolution": resolutionFromDimensionsPort(width, height), "frameRate": frameRate, "bitDepth": bitDepth,
		"hdr": arrayOrEmpty(parseNullableJSONString(hdrRaw)), "audio": arrayOrEmpty(parseNullableJSONString(audioRaw)),
		"subtitles": arrayOrEmpty(parseNullableJSONString(subtitlesRaw)), "container": nullableStringAny(container),
		"durationMs": durationValue, "bitrate": bitrateValue,
		"audioLanguages": arrayOrEmpty(parseNullableJSONString(audioLanguagesRaw)), "audioLanguageConfidence": confidence,
		"titles": []any{}, "analyzedAt": analyzedAt.Int64, "analyzerVersion": analyzerVersion.String,
	}
	return map[string]any{"cached": cached, "identity": identity, "reason": "hit"}, nil
}

func (s *Server) handleMediaFileAnalysis(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	id := r.PathValue("id")
	var path string
	err := s.db.QueryRow(r.Context(), `SELECT path FROM media_files WHERE id = ?`, id).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "File not found"})
		return nil
	}
	if err != nil {
		return err
	}
	lookup, err := s.lookupAnalysis(r, path)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, lookup)
	return nil
}

func (s *Server) handleSystemBackups(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	rows, err := s.queryMaps(r.Context(), `SELECT * FROM backups ORDER BY at DESC LIMIT 20`)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

func (s *Server) handleSystemBackupStart(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "system.backup", Payload: map[string]any{}, Category: "user",
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobValue})
	return nil
}

func (s *Server) handleSystemLogs(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	limit, err := queryDefaultInt(r, "limit", 200)
	if err != nil {
		return err
	}
	rows, err := s.queryMaps(r.Context(),
		`SELECT id, at, level, category, title, message, item_id FROM activity WHERE level IN ('warn','error') ORDER BY at DESC LIMIT ?`, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}
