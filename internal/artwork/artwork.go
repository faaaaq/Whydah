// Package artwork ports packages/core/src/artwork/service.ts: JPEG
// normalization (EXIF rotation, quality 92), poster/fanart overrides, sidecar
// files, and label overlays such as resolution/HDR/audio/codec/rating badges.
package artwork

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	_ "image/gif"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// Kind is poster or fanart.
type Kind string

// Artwork kinds.
const (
	KindPoster Kind = "poster"
	KindFanart Kind = "fanart"
)

// OverlayOptions mirrors Node OverlayOptions.
type OverlayOptions struct {
	Resolution bool
	HDR        bool
	Audio      bool
	Codec      bool
	Position   string
	Size       string
	Rating     string
}

// Service stores and renders artwork overrides.
type Service struct {
	db        *db.Raw
	logger    *slog.Logger
	configDir   string
	ffmpeg      string
	client      *http.Client
	imageClient *http.Client
	imageHosts  map[string]bool
	nowMs       func() int64
}

// NewService creates an artwork service.
func NewService(raw *db.Raw, configDir string, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	ffmpegPath := os.Getenv("WHYDAH_FFMPEG_PATH")
	if ffmpegPath == "" {
		ffmpegPath = os.Getenv("FFMPEG_PATH")
	}
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	return &Service{
		db: raw, logger: logger, configDir: configDir, ffmpeg: ffmpegPath,
		client:      &http.Client{Timeout: 30 * time.Second},
		imageClient: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
		imageHosts:  map[string]bool{"image.tmdb.org": true, "artworks.thetvdb.com": true},
		nowMs:       func() int64 { return time.Now().UnixMilli() },
	}
}

func (s *Service) dir(itemID string) string { return filepath.Join(s.configDir, "artwork", itemID) }

type itemRow struct {
	id     string
	images sql.NullString
	kind   sql.NullString
}

func (s *Service) item(ctx context.Context, itemID string) (itemRow, error) {
	var row itemRow
	err := s.db.QueryRow(ctx, `SELECT id, images, kind FROM library_items WHERE id = ?`, itemID).Scan(&row.id, &row.images, &row.kind)
	if errors.Is(err, sql.ErrNoRows) {
		return row, apierr.NotFound("Library item")
	}
	return row, err
}

func (s *Service) itemFolder(ctx context.Context, itemID string) (string, error) {
	var path sql.NullString
	err := s.db.QueryRow(ctx, `SELECT path FROM media_files WHERE item_id = ? AND status != 'missing' ORDER BY id LIMIT 1`, itemID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) || !path.Valid {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return filepath.Dir(path.String), nil
}

type overrideRow struct {
	id             string
	sourceURL      sql.NullString
	filePath       string
	originalImages sql.NullString
	updatedAt      int64
}

func (s *Service) override(ctx context.Context, itemID string, kind Kind) (*overrideRow, error) {
	var row overrideRow
	err := s.db.QueryRow(ctx, `SELECT id, source_url, file_path, original_images, updated_at FROM artwork_overrides WHERE item_id = ? AND kind = ?`, itemID, string(kind)).Scan(&row.id, &row.sourceURL, &row.filePath, &row.originalImages, &row.updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ListEntry is one override listing.
type ListEntry struct {
	Kind      Kind   `json:"kind"`
	URL       string `json:"url"`
	UpdatedAt int64  `json:"updatedAt"`
}

// List returns overrides for an item.
func (s *Service) List(ctx context.Context, itemID string) ([]ListEntry, error) {
	rows, err := s.db.Query(ctx, `SELECT kind, updated_at FROM artwork_overrides WHERE item_id = ?`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ListEntry{}
	for rows.Next() {
		var kind string
		var updated int64
		if err := rows.Scan(&kind, &updated); err != nil {
			return nil, err
		}
		out = append(out, ListEntry{Kind: Kind(kind), URL: fmt.Sprintf("/api/v1/library/%s/artwork/%s?v=%d", itemID, kind, updated), UpdatedAt: updated})
	}
	return out, rows.Err()
}

// SaveURL fetches and saves artwork from a URL.
func (s *Service) SaveURL(ctx context.Context, itemID string, kind Kind, url string) (string, error) {
	data, err := s.fetch(ctx, url)
	if err != nil {
		return "", err
	}
	return s.SaveBuffer(ctx, itemID, kind, data)
}

// SaveBuffer normalizes and saves artwork bytes.
func (s *Service) SaveBuffer(ctx context.Context, itemID string, kind Kind, buffer []byte) (string, error) {
	item, err := s.item(ctx, itemID)
	if err != nil {
		return "", err
	}
	normalized, err := NormalizeJPEG(buffer, s.ffmpeg)
	if err != nil {
		return "", err
	}
	dir := s.dir(itemID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	filePath := filepath.Join(dir, string(kind)+".jpg")
	if err := os.WriteFile(filePath, normalized, 0o644); err != nil {
		return "", err
	}
	existing, err := s.override(ctx, itemID, kind)
	if err != nil {
		return "", err
	}
	originalImages := "[]"
	var existingID string
	if existing != nil {
		existingID = existing.id
		if existing.originalImages.Valid && existing.originalImages.String != "" {
			originalImages = existing.originalImages.String
		} else if item.images.Valid && item.images.String != "" {
			originalImages = item.images.String
		}
	} else {
		existingID = ids.NewULID()
		if item.images.Valid && item.images.String != "" {
			originalImages = item.images.String
		}
	}
	now := s.nowMs()
	if _, err := s.db.Exec(ctx, `INSERT INTO artwork_overrides (id, item_id, kind, source_url, file_path, original_images, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(item_id, kind) DO UPDATE SET source_url = excluded.source_url, file_path = excluded.file_path, updated_at = excluded.updated_at`,
		existingID, itemID, string(kind), nil, filePath, originalImages, now); err != nil {
		return "", err
	}
	served, err := s.rewriteImages(ctx, itemID, kind, originalImages, now)
	if err != nil {
		return "", err
	}
	folder, err := s.itemFolder(ctx, itemID)
	if err == nil && folder != "" {
		sidecar := filepath.Join(folder, string(kind)+".jpg")
		if err := os.WriteFile(sidecar, normalized, 0o644); err != nil {
			s.logger.Warn("could not write artwork sidecar", "path", sidecar, "error", err)
		}
	}
	return served, nil
}

func (s *Service) rewriteImages(ctx context.Context, itemID string, kind Kind, originalImages string, now int64) (string, error) {
	images := parseImages(originalImages)
	served := fmt.Sprintf("/api/v1/library/%s/artwork/%s?v=%d", itemID, string(kind), now)
	next := make([]map[string]any, 0, len(images)+1)
	next = append(next, map[string]any{"url": served, "type": string(kind)})
	for _, image := range images {
		if imageType(image) != string(kind) {
			next = append(next, image)
		}
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return "", err
	}
	if _, err := s.db.Exec(ctx, `UPDATE library_items SET images = ? WHERE id = ?`, string(encoded), itemID); err != nil {
		return "", err
	}
	return served, nil
}

func parseImages(raw string) []map[string]any {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var images []map[string]any
	if err := json.Unmarshal([]byte(raw), &images); err != nil {
		return nil
	}
	return images
}

func imageType(image map[string]any) string {
	value, _ := image["type"].(string)
	return value
}

type storedImage struct{ url string }

// SetOverlay renders label badges onto the poster.
func (s *Service) SetOverlay(ctx context.Context, itemID string, options OverlayOptions) (string, error) {
	item, err := s.item(ctx, itemID)
	if err != nil {
		return "", err
	}
	existing, err := s.override(ctx, itemID, KindPoster)
	if err != nil {
		return "", err
	}
	dir := s.dir(itemID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	basePath := filepath.Join(dir, "poster-base.jpg")
	var base []byte
	if existing != nil && existing.sourceURL.Valid && strings.HasPrefix(existing.sourceURL.String, "/") {
		base, err = os.ReadFile(existing.sourceURL.String)
		if err != nil {
			return "", err
		}
	} else if existing != nil {
		base, err = os.ReadFile(existing.filePath)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(basePath, base, 0o644); err != nil {
			return "", err
		}
	} else {
		images := parseImages(item.images.String)
		var posterURL string
		for _, image := range images {
			if imageType(image) == "poster" {
				if url, ok := image["url"].(string); ok {
					posterURL = url
					break
				}
			}
		}
		if posterURL == "" {
			return "", apierr.NotFound("Poster artwork")
		}
		data, err := s.fetch(ctx, posterURL)
		if err != nil {
			return "", err
		}
		base, err = NormalizeJPEG(data, s.ffmpeg)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(basePath, base, 0o644); err != nil {
			return "", err
		}
	}
	rendered, err := s.renderOverlay(ctx, base, itemID, options)
	if err != nil {
		return "", err
	}
	filePath := filepath.Join(dir, "poster.jpg")
	if err := os.WriteFile(filePath, rendered, 0o644); err != nil {
		return "", err
	}
	now := s.nowMs()
	originalImages := "[]"
	existingID := ids.NewULID()
	if existing != nil {
		existingID = existing.id
		if existing.originalImages.Valid && existing.originalImages.String != "" {
			originalImages = existing.originalImages.String
		} else if item.images.Valid && item.images.String != "" {
			originalImages = item.images.String
		}
	} else if item.images.Valid && item.images.String != "" {
		originalImages = item.images.String
	}
	if _, err := s.db.Exec(ctx, `INSERT INTO artwork_overrides (id, item_id, kind, source_url, file_path, original_images, updated_at)
		VALUES (?, ?, 'poster', ?, ?, ?, ?)
		ON CONFLICT(item_id, kind) DO UPDATE SET source_url = excluded.source_url, file_path = excluded.file_path, updated_at = excluded.updated_at`,
		existingID, itemID, basePath, filePath, originalImages, now); err != nil {
		return "", err
	}
	served, err := s.rewriteImages(ctx, itemID, KindPoster, originalImages, now)
	if err != nil {
		return "", err
	}
	folder, err := s.itemFolder(ctx, itemID)
	if err == nil && folder != "" {
		_ = os.WriteFile(filepath.Join(folder, "poster.jpg"), rendered, 0o644)
	}
	return served, nil
}

func (s *Service) renderOverlay(ctx context.Context, buffer []byte, itemID string, options OverlayOptions) ([]byte, error) {
	var videoJSON, hdrJSON, audioJSON sql.NullString
	err := s.db.QueryRow(ctx, `SELECT ma.video, ma.hdr, ma.audio FROM media_files mf JOIN media_analysis ma ON ma.id = mf.analysis_id
		WHERE mf.item_id = ? AND mf.status != 'missing' AND mf.analysis_id IS NOT NULL LIMIT 1`, itemID).Scan(&videoJSON, &hdrJSON, &audioJSON)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var video struct {
		Width  int    `json:"width"`
		Height int    `json:"height"`
		Codec  string `json:"codec"`
	}
	if videoJSON.Valid && videoJSON.String != "" {
		_ = json.Unmarshal([]byte(videoJSON.String), &video)
	}
	var hdr []string
	if hdrJSON.Valid && hdrJSON.String != "" {
		_ = json.Unmarshal([]byte(hdrJSON.String), &hdr)
	}
	var audio []struct {
		Codec    string `json:"codec"`
		Channels int    `json:"channels"`
	}
	if audioJSON.Valid && audioJSON.String != "" {
		_ = json.Unmarshal([]byte(audioJSON.String), &audio)
	}
	var rating, imdbRating, rtRating sql.NullFloat64
	_ = s.db.QueryRow(ctx, `SELECT rating, imdb_rating, rt_rating FROM library_items WHERE id = ?`, itemID).Scan(&rating, &imdbRating, &rtRating)

	labels := []string{}
	if options.Rating == "tmdb" && rating.Valid {
		labels = append(labels, fmt.Sprintf("TMDB %.1f", rating.Float64))
	}
	if options.Rating == "imdb" && imdbRating.Valid {
		labels = append(labels, fmt.Sprintf("IMDb %.1f", imdbRating.Float64))
	}
	if options.Rating == "rt" && rtRating.Valid {
		labels = append(labels, fmt.Sprintf("RT %.0f%%", rtRating.Float64))
	}
	if options.Resolution && video.Width > 0 && video.Height > 0 {
		label := "SD"
		switch {
		case video.Width >= 3800:
			label = "4K"
		case video.Height >= 1000 || video.Width >= 1900:
			label = "1080p"
		case video.Height >= 700:
			label = "720p"
		}
		labels = append(labels, label)
	}
	if options.HDR && len(hdr) > 0 {
		has := func(value string) bool {
			for _, item := range hdr {
				if item == value {
					return true
				}
			}
			return false
		}
		switch {
		case has("dolby_vision"):
			labels = append(labels, "DV")
		case has("hdr10_plus"):
			labels = append(labels, "HDR10+")
		case has("hdr10"):
			labels = append(labels, "HDR10")
		case has("hlg"):
			labels = append(labels, "HLG")
		}
	}
	if options.Audio && len(audio) > 0 && audio[0].Codec != "" {
		channels := ""
		switch audio[0].Channels {
		case 8:
			channels = "7.1"
		case 6:
			channels = "5.1"
		case 2:
			channels = "2.0"
		}
		label := strings.ToUpper(audio[0].Codec)
		if channels != "" {
			label += " " + channels
		}
		labels = append(labels, label)
	}
	if options.Codec && video.Codec != "" {
		labels = append(labels, strings.ToUpper(video.Codec))
	}
	if len(labels) == 0 {
		return buffer, nil
	}
	img, format, err := image.Decode(bytes.NewReader(buffer))
	if err != nil {
		// Try ffmpeg conversion first; if that fails, return original bytes.
		converted, ferr := ffmpegToJPEG(buffer, s.ffmpeg)
		if ferr != nil {
			return buffer, nil
		}
		img, format, err = image.Decode(bytes.NewReader(converted))
		if err != nil {
			return buffer, nil
		}
		_ = format
	}
	rendered := DrawLabels(img, labels, options)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, rendered, &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Reset removes overrides and restores original images.
func (s *Service) Reset(ctx context.Context, itemID string, kind *Kind) error {
	var rows []overrideRow
	var kinds []Kind
	if kind != nil {
		row, err := s.override(ctx, itemID, *kind)
		if err != nil {
			return err
		}
		if row == nil {
			return nil
		}
		rows = []overrideRow{*row}
	} else {
		found, err := s.db.Query(ctx, `SELECT id, source_url, file_path, original_images, updated_at FROM artwork_overrides WHERE item_id = ?`, itemID)
		if err != nil {
			return err
		}
		defer found.Close()
		for found.Next() {
			row, err := scanOverride(found)
			if err != nil {
				return err
			}
			rows = append(rows, row)
		}
		if err := found.Err(); err != nil {
			return err
		}
	}
	if len(rows) == 0 {
		return nil
	}
	// Fetch kinds for file cleanup.
	for _, row := range rows {
		var k string
		_ = s.db.QueryRow(ctx, `SELECT kind FROM artwork_overrides WHERE id = ?`, row.id).Scan(&k)
		kinds = append(kinds, Kind(k))
	}
	item, err := s.item(ctx, itemID)
	if err != nil {
		return err
	}
	images := parseImages(item.images.String)
	removed := map[string]bool{}
	for _, k := range kinds {
		removed[string(k)] = true
	}
	var original []map[string]any
	restored := ""
	for _, row := range rows {
		if row.originalImages.Valid && row.originalImages.String != "" {
			restored = row.originalImages.String
			break
		}
	}
	if restored != "" {
		original = parseImages(restored)
	} else {
		for _, image := range images {
			if !removed[imageType(image)] {
				original = append(original, image)
			}
		}
	}
	encoded, err := json.Marshal(original)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE library_items SET images = ? WHERE id = ?`, string(encoded), itemID); err != nil {
		return err
	}
	folder, _ := s.itemFolder(ctx, itemID)
	for i, row := range rows {
		_ = os.Remove(row.filePath)
		if row.sourceURL.Valid && strings.HasPrefix(row.sourceURL.String, "/") {
			_ = os.Remove(row.sourceURL.String)
		}
		if folder != "" && i < len(kinds) {
			name := string(kinds[i]) + ".jpg"
			_ = os.Remove(filepath.Join(folder, name))
		}
	}
	if kind != nil {
		_, err := s.db.Exec(ctx, `DELETE FROM artwork_overrides WHERE item_id = ? AND kind = ?`, itemID, string(*kind))
		return err
	}
	_, err = s.db.Exec(ctx, `DELETE FROM artwork_overrides WHERE item_id = ?`, itemID)
	return err
}

func scanOverride(rows interface{ Scan(...any) error }) (overrideRow, error) {
	var row overrideRow
	err := rows.Scan(&row.id, &row.sourceURL, &row.filePath, &row.originalImages, &row.updatedAt)
	return row, err
}

// FileData is artwork bytes + mime.
type FileData struct {
	Data []byte
	MIME string
}

// File returns stored artwork bytes.
func (s *Service) File(ctx context.Context, itemID string, kind Kind) (*FileData, error) {
	row, err := s.override(ctx, itemID, kind)
	if err != nil || row == nil {
		return nil, err
	}
	data, err := os.ReadFile(row.filePath)
	if err != nil {
		return nil, nil
	}
	return &FileData{Data: data, MIME: "image/jpeg"}, nil
}

func (s *Service) fetch(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("artwork: fetch status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

// NormalizeJPEG decodes an image, applies EXIF rotation, and encodes JPEG q92.
// WebP and other formats unsupported by the stdlib are converted via ffmpeg
// when available.
func NormalizeJPEG(buffer []byte, ffmpegPath string) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(buffer))
	if err != nil {
		converted, ferr := ffmpegToJPEG(buffer, ffmpegPath)
		if ferr != nil {
			return nil, err
		}
		img, _, err = image.Decode(bytes.NewReader(converted))
		if err != nil {
			return nil, err
		}
		buffer = converted
	}
	if orientation := jpegOrientation(buffer); orientation != 1 && orientation != 0 {
		img = rotateImage(img, orientation)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 92}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func ffmpegToJPEG(buffer []byte, ffmpegPath string) ([]byte, error) {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	cmd := exec.Command(ffmpegPath, "-v", "error", "-i", "pipe:0", "-frames:v", "1", "-f", "image2pipe", "-c:v", "mjpeg", "pipe:1")
	cmd.Stdin = bytes.NewReader(buffer)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if out.Len() == 0 {
		return nil, errors.New("artwork: empty ffmpeg output")
	}
	return out.Bytes(), nil
}

// jpegOrientation extracts EXIF orientation (tag 0x0112) from a JPEG APP1 segment.
func jpegOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	offset := 2
	for offset+4 <= len(data) {
		if data[offset] != 0xFF {
			break
		}
		marker := data[offset+1]
		if marker == 0xDA || marker == 0xD9 {
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[offset+2 : offset+4]))
		if segLen < 2 || offset+2+segLen > len(data)+2 {
			break
		}
		segment := data[offset+4 : offset+2+segLen]
		if marker == 0xE1 && len(segment) > 6 && string(segment[:4]) == "Exif" {
			tiff := segment[6:]
			return parseTIFFOrientation(tiff)
		}
		offset += 2 + segLen
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.LittleEndian
	if tiff[0] == 'M' && tiff[1] == 'M' {
		order = binary.BigEndian
	} else if !(tiff[0] == 'I' && tiff[1] == 'I') {
		return 1
	}
	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset+2 > len(tiff) {
		return 1
	}
	count := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	pos := ifdOffset + 2
	for i := 0; i < count; i++ {
		entry := pos + i*12
		if entry+12 > len(tiff) {
			break
		}
		tag := order.Uint16(tiff[entry : entry+2])
		if tag == 0x0112 {
			value := int(order.Uint16(tiff[entry+8 : entry+10]))
			if value >= 1 && value <= 8 {
				return value
			}
			return 1
		}
	}
	return 1
}

func rotateImage(src image.Image, orientation int) image.Image {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	swap := orientation >= 5
	outW, outH := w, h
	if swap {
		outW, outH = h, w
	}
	out := image.NewRGBA(image.Rect(0, 0, outW, outH))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orientation {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			default:
				dx, dy = x, y
			}
			out.Set(dx, dy, src.At(bounds.Min.X+x, bounds.Min.Y+y))
		}
	}
	return out
}

// DrawLabels draws Node-style label badges onto img.
func DrawLabels(img image.Image, labels []string, options OverlayOptions) image.Image {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(canvas, canvas.Bounds(), img, bounds.Min, draw.Src)
	scale := 0.035
	switch options.Size {
	case "small":
		scale = 0.028
	case "large":
		scale = 0.045
	}
	size := int(math.Max(18, math.Round(float64(width)*scale)))
	pad := int(math.Round(float64(size) * 0.45))
	line := size + pad
	right := options.Position == "" || strings.HasSuffix(options.Position, "right")
	bottom := strings.HasPrefix(options.Position, "bottom")
	for index, label := range labels {
		offset := index
		if bottom {
			offset = len(labels) - 1 - index
		}
		var y int
		if bottom {
			y = height - pad - offset*line
		} else {
			y = pad + size + offset*line
		}
		boxWidth := int(math.Round(float64(len(label))*float64(size)*0.62 + float64(pad)*1.4))
		boxX := pad
		if right {
			boxX = width - boxWidth - pad
		}
		boxY := y - size
		radius := int(math.Round(float64(size) * 0.25))
		fillRoundedRect(canvas, boxX, boxY, boxWidth, size+int(float64(pad)*0.8), radius, color.RGBA{0, 0, 0, 184})
		textX := boxX + pad/2
		if right {
			textWidth := textWidth(label, size)
			textX = boxX + boxWidth - pad/2 - textWidth
		}
		drawText(canvas, label, textX, boxY, size, color.White)
	}
	return canvas
}

func fillRoundedRect(img *image.RGBA, x, y, w, h, r int, c color.Color) {
	if r > w/2 {
		r = w / 2
	}
	if r > h/2 {
		r = h / 2
	}
	for yy := y; yy < y+h; yy++ {
		for xx := x; xx < x+w; xx++ {
			if xx < 0 || yy < 0 || xx >= img.Bounds().Dx() || yy >= img.Bounds().Dy() {
				continue
			}
			cx, cy := xx, yy
			if xx < x+r && yy < y+r {
				cx, cy = x+r, y+r
			} else if xx >= x+w-r && yy < y+r {
				cx, cy = x+w-r-1, y+r
			} else if xx < x+r && yy >= y+h-r {
				cx, cy = x+r, y+h-r-1
			} else if xx >= x+w-r && yy >= y+h-r {
				cx, cy = x+w-r-1, y+h-r-1
			}
			dist := math.Hypot(float64(xx-cx), float64(yy-cy))
			insideCorner := (xx < x+r || xx >= x+w-r) && (yy < y+r || yy >= y+h-r)
			if insideCorner && dist > float64(r) {
				continue
			}
			img.Set(xx, yy, c)
		}
	}
}

func textWidth(label string, size int) int {
	advance := glyphAdvance(size)
	return len([]rune(label)) * advance
}

func glyphAdvance(size int) int {
	// 5px glyph + 1px spacing, scaled from an 8px cell to size.
	return int(math.Max(1, math.Round(float64(size)*6.0/8.0)))
}

func drawText(img *image.RGBA, label string, x, y, size int, c color.Color) {
	advance := glyphAdvance(size)
	scale := float64(size) / 8.0
	for i, r := range []rune(label) {
		glyph := glyphFor(r)
		gx := x + i*advance
		for row := 0; row < 7; row++ {
			for col := 0; col < 5; col++ {
				if glyph[row]&(1<<(4-col)) == 0 {
					continue
				}
				px := gx + int(float64(col)*scale)
				py := y + int(float64(row)*scale)
				wpx := int(math.Max(1, scale))
				for dy := 0; dy < wpx; dy++ {
					for dx := 0; dx < wpx; dx++ {
						if px+dx >= 0 && py+dy >= 0 && px+dx < img.Bounds().Dx() && py+dy < img.Bounds().Dy() {
							img.Set(px+dx, py+dy, c)
						}
					}
				}
			}
		}
	}
}

// glyphFor returns a 5x7 bitmap for ASCII letters/digits/punctuation. Lowercase
// letters map to their uppercase shapes (badges are mostly uppercase labels).
func glyphFor(r rune) [7]byte {
	if r >= 'a' && r <= 'z' {
		r = r - 'a' + 'A'
	}
	if glyph, ok := glyphs[r]; ok {
		return glyph
	}
	return glyphs[' ']
}

var glyphs = map[rune][7]byte{
	' ': {0, 0, 0, 0, 0, 0, 0},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x0E, 0x11, 0x01, 0x06, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x0A, 0x04, 0x04, 0x04, 0x0A, 0x11},
	'Y': {0x11, 0x0A, 0x04, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
	'.': {0, 0, 0, 0, 0, 0x0C, 0x0C},
	'%': {0x18, 0x19, 0x02, 0x04, 0x08, 0x13, 0x03},
	'+': {0, 0x04, 0x04, 0x1F, 0x04, 0x04, 0},
	'/': {0x01, 0x01, 0x02, 0x04, 0x08, 0x10, 0x10},
	'-': {0, 0, 0, 0x1F, 0, 0, 0},
}

var _ = png.Decode
