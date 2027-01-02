package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/htmlutil"
	"github.com/faaaaq/whydah/internal/indexers"
	"github.com/faaaaq/whydah/internal/jobs"
)

func (s *Server) handleLibrarySync(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	qualityProfileID, err := optionalString(body, "qualityProfileId")
	if err != nil {
		return err
	}
	rootFolderID := r.PathValue("rootFolderId")
	roots, err := s.catalogService().RootFolders(r.Context())
	if err != nil {
		return err
	}
	var root *string
	var rootPath, rootCategory string
	for i := range roots {
		if roots[i].ID == rootFolderID {
			root = &roots[i].ID
			rootPath = roots[i].Path
			rootCategory = roots[i].Category
			break
		}
	}
	if root == nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Root folder not found"})
		return nil
	}
	profiles, err := s.catalogService().QualityProfiles(r.Context())
	if err != nil {
		return err
	}
	profileID := ""
	if qualityProfileID != nil {
		profileID = *qualityProfileID
	} else if len(profiles) > 0 {
		profileID = profiles[0].ID
	}
	if profileID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "No quality profile exists"})
		return nil
	}
	kind := "series"
	if rootCategory == "movies" {
		kind = "movie"
	} else if rootCategory == "anime" {
		kind = "anime"
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "library.sync", Category: "user",
		Payload: map[string]any{
			"rootFolderId": rootFolderID, "path": rootPath, "kind": kind, "qualityProfileId": profileID,
		},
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

func (s *Server) handleLibrarySyncStatus(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	files := map[string]int64{}
	rows, err := s.db.Query(r.Context(), `SELECT status, COUNT(*) AS n FROM media_files GROUP BY status`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var status string
		var count int64
		if err := rows.Scan(&status, &count); err != nil {
			rows.Close()
			return err
		}
		files[status] = count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	items := map[string]int64{}
	itemRows, err := s.db.Query(r.Context(), `SELECT kind, COUNT(*) AS n FROM library_items GROUP BY kind`)
	if err != nil {
		return err
	}
	for itemRows.Next() {
		var kind string
		var count int64
		if err := itemRows.Scan(&kind, &count); err != nil {
			itemRows.Close()
			return err
		}
		items[kind] = count
	}
	if err := itemRows.Err(); err != nil {
		itemRows.Close()
		return err
	}
	itemRows.Close()
	var linked, folders int64
	if err := s.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM episodes WHERE has_file = 1`).Scan(&linked); err != nil {
		return err
	}
	if err := s.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM library_folder_hints`).Scan(&folders); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"files": files, "items": items, "episodesWithFiles": linked, "rememberedFolders": folders,
	})
	return nil
}

func (s *Server) handleLibrarySyncUnresolved(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), `SELECT path FROM media_files WHERE status = 'unmapped' ORDER BY path LIMIT 500`)
	if err != nil {
		return err
	}
	defer rows.Close()
	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return err
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, paths)
	return nil
}

const torznabCapsXML = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="0.1" title="Whydah"/>
  <limits default="100" max="100"/>
  <searching>
    <search available="yes" supportedParams="q"/>
    <tv-search available="yes" supportedParams="q,season,ep"/>
    <movie-search available="yes" supportedParams="q,imdbid"/>
  </searching>
  <categories>
    <category id="2000" name="Movies"/>
    <category id="5000" name="TV"/>
    <category id="5070" name="TV/Anime"/>
  </categories>
</caps>`

func torznabItemXML(raw indexers.Result) string {
	link := raw.DownloadURL
	if link == "" {
		link = raw.MagnetURL
	}
	if link == "" {
		link = raw.InfoURL
	}
	if link == "" {
		link = raw.GUID
	}
	attrs := []string{}
	if raw.Seeders != nil {
		attrs = append(attrs, fmt.Sprintf(`<torznab:attr name="seeders" value="%d"/>`, *raw.Seeders))
	}
	if raw.Leechers != nil {
		attrs = append(attrs, fmt.Sprintf(`<torznab:attr name="peers" value="%d"/>`, *raw.Leechers))
	}
	if raw.Grabs != nil {
		attrs = append(attrs, fmt.Sprintf(`<torznab:attr name="grabs" value="%d"/>`, *raw.Grabs))
	}
	if raw.MagnetURL != "" {
		attrs = append(attrs, `<torznab:attr name="magneturl" value="`+htmlutil.XMLEscape(raw.MagnetURL)+`"/>`)
	}
	if raw.InfoHash != "" {
		attrs = append(attrs, `<torznab:attr name="infohash" value="`+htmlutil.XMLEscape(raw.InfoHash)+`"/>`)
	}
	if len(raw.Categories) > 0 && raw.Categories[0] != 0 {
		attrs = append(attrs, fmt.Sprintf(`<torznab:attr name="category" value="%d"/>`, raw.Categories[0]))
	}
	pubDate := time.UnixMilli(raw.PublishDate).UTC().Format(http.TimeFormat)
	var builder strings.Builder
	builder.WriteString("<item>")
	builder.WriteString("<title>" + htmlutil.XMLEscape(raw.Title) + "</title>")
	builder.WriteString(`<guid isPermaLink="false">` + htmlutil.XMLEscape(raw.GUID) + `</guid>`)
	builder.WriteString("<link>" + htmlutil.XMLEscape(link) + "</link>")
	builder.WriteString("<pubDate>" + pubDate + "</pubDate>")
	builder.WriteString(`<enclosure url="` + htmlutil.XMLEscape(link) + `" length="` + strconv.FormatInt(raw.Size, 10) + `" type="application/x-bittorrent"/>`)
	for _, attr := range attrs {
		builder.WriteString(attr)
	}
	builder.WriteString("</item>")
	return builder.String()
}

func (s *Server) handleTorznabProxy(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	query := r.URL.Query()
	get := func(key string) (string, bool) {
		values, present := query[key]
		if !present {
			return "", false
		}
		if len(values) == 0 {
			return "", true
		}
		return values[0], true
	}
	w.Header().Set("content-type", "application/xml; charset=utf-8")
	t, present := get("t")
	if !present {
		t = "search"
	}
	if t == "caps" {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(torznabCapsXML))
		return nil
	}
	cat, _ := get("cat")
	kind := "series"
	if t == "movie" || strings.HasPrefix(cat, "2") {
		kind = "movie"
	}
	searchRequest := indexers.SearchRequest{}
	if value, present := get("q"); present {
		searchRequest.Query = value
	}
	if value, present := get("season"); present && value != "" {
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil {
			parsed = 0
		}
		number := int(parsed)
		searchRequest.Season = &number
	}
	if value, present := get("ep"); present && value != "" {
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil {
			parsed = 0
		}
		number := int(parsed)
		searchRequest.Episode = &number
	}
	if value, present := get("imdbid"); present {
		searchRequest.ImdbID = value
	}
	limit := 100
	if value, present := get("limit"); present {
		parsed, err := strconv.ParseFloat(value, 64)
		if err != nil {
			parsed = 0
		}
		if parsed < 100 {
			limit = int(parsed)
		}
	}
	searchRequest.Limit = &limit
	outcome, err := s.indexerSvc.Search(r.Context(), kind, searchRequest)
	if err != nil {
		return err
	}
	filterID := r.PathValue("id")
	var builder strings.Builder
	for _, result := range outcome.Results {
		if filterID != "" && result.IndexerID != filterID {
			continue
		}
		builder.WriteString(torznabItemXML(result))
	}
	body := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>Whydah</title><description>Whydah unified indexers</description>` + builder.String() + `</channel></rss>`
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
	return nil
}
