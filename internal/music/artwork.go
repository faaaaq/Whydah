package music

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/db"
)

const artworkCacheTTL = 30 * 24 * time.Hour

var allowedImageHosts = map[string]bool{
	"coverartarchive.org": true, "i.scdn.co": true, "cdn-images.dzcdn.net": true,
	"e-cdns-images.dzcdn.net": true, "is1-ssl.mzstatic.com": true, "is2-ssl.mzstatic.com": true,
	"is3-ssl.mzstatic.com": true, "is4-ssl.mzstatic.com": true, "is5-ssl.mzstatic.com": true,
}

var bracketSuffixPattern = regexp.MustCompile(`\s*[\(\[][^\)\]]*[\)\]]\s*$`)

func albumTitleKeys(title string) map[string]bool {
	keys := map[string]bool{}
	add := func(key string) {
		if key == "" {
			return
		}
		keys[key] = true
		if strings.HasPrefix(key, "the ") {
			keys[key[4:]] = true
		}
	}
	add(NormalizeMatchName(title))
	without := strings.TrimSpace(bracketSuffixPattern.ReplaceAllString(title, ""))
	add(NormalizeMatchName(without))
	add(EditionlessTitleKey(title))
	return keys
}

func albumTitlesMatch(candidate, target string) bool {
	targetKeys := albumTitleKeys(target)
	if len(targetKeys) == 0 {
		return false
	}
	for key := range albumTitleKeys(candidate) {
		if targetKeys[key] {
			return true
		}
	}
	return false
}

func artworkURL(url string) string {
	re := regexp.MustCompile(`/\d+x\d+bb\.`)
	return re.ReplaceAllString(url, "/600x600bb.")
}

// DetectImageType mirrors detectImageType.
func DetectImageType(data []byte) string {
	if len(data) >= 8 && data[0] == 0x89 && data[1] == 0x50 {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 {
		return "image/jpeg"
	}
	if len(data) >= 12 && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return "application/octet-stream"
}

// ArtworkService mirrors MusicArtworkService.
type ArtworkService struct {
	DB         *db.Raw
	ConfigDir  string
	Logger     *slog.Logger
	FFmpegPath string
	Fetch      func(ctx context.Context, req *http.Request) (*http.Response, error)
	cacheDir   string
}

// NewArtworkService creates an artwork service.
func NewArtworkService(raw *db.Raw, configDir string, logger *slog.Logger, ffmpegPath string) *ArtworkService {
	return &ArtworkService{
		DB: raw, ConfigDir: configDir, Logger: logger, FFmpegPath: ffmpegPath,
		cacheDir: filepath.Join(configDir, "artwork", "music"),
	}
}

func (s *ArtworkService) doFetch(ctx context.Context, req *http.Request) (*http.Response, error) {
	if s.Fetch != nil {
		return s.Fetch(ctx, req)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	return client.Do(req)
}

func (s *ArtworkService) extractCover(ctx context.Context, filePath string) []byte {
	bin := s.FFmpegPath
	if bin == "" {
		bin = "ffmpeg"
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "-v", "error", "-i", filePath, "-map", "0:v:0", "-c", "copy", "-f", "image2pipe", "pipe:1")
	data, err := cmd.Output()
	if err != nil || len(data) == 0 || len(data) > 12*1024*1024 {
		return nil
	}
	if DetectImageType(data) == "application/octet-stream" {
		return nil
	}
	return data
}

func (s *ArtworkService) embeddedAlbumCover(ctx context.Context, albumID string) []byte {
	row, err := queryMapOne(ctx, s.DB,
		`SELECT f.root, f.relative_path FROM music_files f
		 WHERE f.album_id = ? AND f.variant_role = 'primary' ORDER BY f.id LIMIT 1`, albumID)
	if err != nil || row == nil {
		return nil
	}
	absolute, err := ResolveInsideRoot(valString(row, "root"), valString(row, "relative_path"))
	if err != nil {
		return nil
	}
	return s.extractCover(ctx, absolute)
}

func (s *ArtworkService) fileName(kind, id string) string {
	sum := sha1.Sum([]byte(id))
	return filepath.Join(s.cacheDir, kind+"-"+hex.EncodeToString(sum[:])+".img")
}

func (s *ArtworkService) cached(file string) []byte {
	metaPath := file + ".json"
	if _, err := os.Stat(metaPath); err != nil {
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	metaRaw, err := os.ReadFile(metaPath)
	if err != nil {
		return nil
	}
	var meta struct {
		ExpiresAt int64 `json:"expiresAt"`
	}
	if json.Unmarshal(metaRaw, &meta) != nil || meta.ExpiresAt == 0 || meta.ExpiresAt < nowMs() {
		return nil
	}
	return data
}

func (s *ArtworkService) store(file string, data []byte) {
	if os.MkdirAll(s.cacheDir, 0o755) != nil {
		return
	}
	_ = os.WriteFile(file, data, 0o644)
	meta, _ := json.Marshal(map[string]int64{"expiresAt": nowMs() + artworkCacheTTL.Milliseconds()})
	_ = os.WriteFile(file+".json", meta, 0o644)
}

func (s *ArtworkService) fetchImage(ctx context.Context, rawURL string) []byte {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	if parsed.Scheme != "https" || !allowedImageHosts[strings.ToLower(parsed.Hostname())] {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("user-agent", "Whydah/1.2")
	response, err := s.doFetch(reqCtx, req)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Warn("music artwork download failed", "err", err, "url", rawURL)
		}
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil
	}
	finalURL := response.Request.URL
	if finalURL == nil || finalURL.Scheme != "https" {
		return nil
	}
	contentType := strings.ToLower(strings.TrimSpace(strings.Split(response.Header.Get("content-type"), ";")[0]))
	if contentType != "image/jpeg" && contentType != "image/jpg" && contentType != "image/png" && contentType != "image/webp" {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 12*1024*1024+1))
	if err != nil || len(body) == 0 || len(body) > 12*1024*1024 {
		return nil
	}
	return body
}

func (s *ArtworkService) deezerSearch(ctx context.Context, endpoint string) ([]map[string]any, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("user-agent", "Whydah/1.2")
	response, err := s.doFetch(reqCtx, req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, errors.New("provider error")
	}
	var parsed map[string]any
	if err := json.NewDecoder(response.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	return objList(parsed["data"]), nil
}

func (s *ArtworkService) deezerArtistImage(ctx context.Context, artistName string) string {
	rows, err := s.deezerSearch(ctx, "https://api.deezer.com/search/artist?q="+url.QueryEscape(artistName)+"&limit=10")
	if err != nil {
		return ""
	}
	for _, row := range rows {
		name := valString(row, "name")
		if name != "" && ArtistNamesEqual(name, artistName, nil) {
			if value := strVal(row["picture_xl"]); value != "" {
				return value
			}
			if value := strVal(row["picture_big"]); value != "" {
				return value
			}
			return ""
		}
	}
	return ""
}

func (s *ArtworkService) deezerArtistID(ctx context.Context, artistName string) (int64, bool) {
	rows, err := s.deezerSearch(ctx, "https://api.deezer.com/search/artist?q="+url.QueryEscape(artistName)+"&limit=10")
	if err != nil {
		return 0, false
	}
	for _, row := range rows {
		name := valString(row, "name")
		if name != "" && ArtistNamesEqual(name, artistName, nil) {
			if id := anyInt64(row["id"]); id != 0 {
				return id, true
			}
		}
	}
	return 0, false
}

func (s *ArtworkService) deezerArtistAlbumCover(ctx context.Context, artistName, albumTitle string) string {
	id, ok := s.deezerArtistID(ctx, artistName)
	if !ok {
		return ""
	}
	rows, err := s.deezerSearch(ctx, "https://api.deezer.com/artist/"+anyToString(id)+"/albums?limit=100")
	if err != nil {
		return ""
	}
	for _, row := range rows {
		title := valString(row, "title")
		if title != "" && albumTitlesMatch(title, albumTitle) {
			if value := strVal(row["cover_xl"]); value != "" {
				return value
			}
			if value := strVal(row["cover_big"]); value != "" {
				return value
			}
			return ""
		}
	}
	return ""
}

func (s *ArtworkService) deezerAlbumCoverByTitle(ctx context.Context, artistName, albumTitle string) string {
	rows, err := s.deezerSearch(ctx, "https://api.deezer.com/search/album?q="+url.QueryEscape(albumTitle)+"&limit=20")
	if err != nil {
		return ""
	}
	for _, row := range rows {
		title := valString(row, "title")
		artist := objMap(row["artist"])
		artistNameCandidate := valString(artist, "name")
		if title != "" && albumTitlesMatch(title, albumTitle) && (artistNameCandidate == "" || ArtistNamesEqual(artistNameCandidate, artistName, nil)) {
			if value := strVal(row["cover_xl"]); value != "" {
				return value
			}
			if value := strVal(row["cover_big"]); value != "" {
				return value
			}
			return ""
		}
	}
	return ""
}

func (s *ArtworkService) itunesAlbumCover(ctx context.Context, artistName, albumTitle string) string {
	endpoint := "https://itunes.apple.com/search?term=" + url.QueryEscape(artistName+" "+albumTitle) + "&entity=album&limit=25&country=US"
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("user-agent", "Whydah/1.2")
	response, err := s.doFetch(reqCtx, req)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return ""
	}
	var parsed map[string]any
	if err := json.NewDecoder(response.Body).Decode(&parsed); err != nil {
		return ""
	}
	for _, row := range objList(parsed["results"]) {
		collection := valString(row, "collectionName")
		artist := valString(row, "artistName")
		if collection != "" && albumTitlesMatch(collection, albumTitle) && (artist == "" || ArtistNamesEqual(artist, artistName, nil)) {
			artwork := firstNonEmpty(strVal(row["artworkUrl100"]), strVal(row["artworkUrl60"]))
			if artwork != "" {
				return artworkURL(artwork)
			}
		}
	}
	return ""
}

func (s *ArtworkService) deezerAlbumCover(ctx context.Context, artistName, albumTitle string) string {
	rows, err := s.deezerSearch(ctx, "https://api.deezer.com/search/album?q="+url.QueryEscape(artistName+" "+albumTitle)+"&limit=10")
	if err != nil {
		return ""
	}
	for _, row := range rows {
		title := valString(row, "title")
		artist := objMap(row["artist"])
		artistCandidate := valString(artist, "name")
		if title != "" && albumTitlesMatch(title, albumTitle) && (artistCandidate == "" || ArtistNamesEqual(artistCandidate, artistName, nil)) {
			if value := strVal(row["cover_xl"]); value != "" {
				return value
			}
			if value := strVal(row["cover_big"]); value != "" {
				return value
			}
			return ""
		}
	}
	return ""
}

// GetArtistImage mirrors getArtistImage.
func (s *ArtworkService) GetArtistImage(ctx context.Context, artistID string) ([]byte, error) {
	artist, err := queryMapOne(ctx, s.DB, `SELECT * FROM music_artists WHERE id = ?`, artistID)
	if err != nil || artist == nil {
		return nil, err
	}
	file := s.fileName("artist", artistID)
	if cached := s.cached(file); cached != nil {
		return cached, nil
	}
	imageURL := valString(artist, "image_url")
	if imageURL == "" {
		imageURL = s.deezerArtistImage(ctx, valString(artist, "name"))
		if imageURL != "" {
			_, _ = s.DB.Exec(ctx, `UPDATE music_artists SET image_url = ? WHERE id = ?`, imageURL, artistID)
		}
	}
	if imageURL != "" {
		if fetched := s.fetchImage(ctx, imageURL); fetched != nil {
			s.store(file, fetched)
			return fetched, nil
		}
	}
	album, err := queryMapOne(ctx, s.DB, `SELECT id FROM music_albums WHERE artist_id = ? ORDER BY COALESCE(year, 9999) ASC, id ASC LIMIT 1`, artistID)
	if err != nil || album == nil {
		return nil, err
	}
	cover := s.embeddedAlbumCover(ctx, valString(album, "id"))
	if cover == nil {
		return nil, nil
	}
	s.store(file, cover)
	return cover, nil
}

var uuidLikePattern = regexp.MustCompile(`(?i)^[0-9a-f-]{36}$`)

// GetAlbumCover mirrors getAlbumCover.
func (s *ArtworkService) GetAlbumCover(ctx context.Context, albumID string) ([]byte, error) {
	album, err := queryMapOne(ctx, s.DB,
		`SELECT al.*, a.name AS artist_name FROM music_albums al JOIN music_artists a ON a.id = al.artist_id WHERE al.id = ?`, albumID)
	if err != nil || album == nil {
		return nil, err
	}
	file := s.fileName("album", albumID)
	if cached := s.cached(file); cached != nil {
		return cached, nil
	}
	if embedded := s.embeddedAlbumCover(ctx, albumID); embedded != nil {
		s.store(file, embedded)
		return embedded, nil
	}
	imageURL := valString(album, "cover_url")
	mbid := valString(album, "musicbrainz_id")
	if imageURL == "" && uuidLikePattern.MatchString(mbid) {
		imageURL = "https://coverartarchive.org/release-group/" + mbid + "/front-500"
	}
	if imageURL == "" {
		artistName := valString(album, "artist_name")
		albumTitle := valString(album, "title")
		imageURL = s.deezerAlbumCover(ctx, artistName, albumTitle)
		if imageURL == "" {
			imageURL = s.deezerArtistAlbumCover(ctx, artistName, albumTitle)
		}
		if imageURL == "" {
			imageURL = s.deezerAlbumCoverByTitle(ctx, artistName, albumTitle)
		}
		if imageURL == "" {
			imageURL = s.itunesAlbumCover(ctx, artistName, albumTitle)
		}
		if imageURL != "" {
			_, _ = s.DB.Exec(ctx, `UPDATE music_albums SET cover_url = ? WHERE id = ?`, imageURL, albumID)
		}
	}
	if imageURL == "" {
		return nil, nil
	}
	fetched := s.fetchImage(ctx, imageURL)
	if fetched == nil {
		return nil, nil
	}
	s.store(file, fetched)
	return fetched, nil
}

var _ = bytes.MinRead
