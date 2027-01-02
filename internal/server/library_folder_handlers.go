package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/naming"
)

func namingValue(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

func (s *Server) namingConfigFor(ctx context.Context, rootFolderID *string) (naming.Config, error) {
	roots, err := s.catalogService().RootFolders(ctx)
	if err != nil {
		return naming.Config{}, err
	}
	var root *catalog.RootFolder
	for i := range roots {
		if rootFolderID != nil && roots[i].ID == *rootFolderID {
			root = &roots[i]
			break
		}
	}
	configs, err := s.catalogService().NamingConfigs(ctx)
	if err != nil {
		return naming.Config{}, err
	}
	presetName := "plex"
	if root != nil && root.NamingPreset != nil {
		presetName = *root.NamingPreset
	}
	var preset *catalog.NamingConfig
	for i := range configs {
		if configs[i].Preset == presetName {
			preset = &configs[i]
			break
		}
	}
	if preset == nil && len(configs) > 0 {
		preset = &configs[0]
	}
	if preset == nil {
		return naming.Config{}, apierr.New("no_naming", "No naming configuration is defined", http.StatusBadRequest, nil)
	}
	return naming.Config{
		MovieFolder:      namingValue(preset.MovieFolder, "{Movie Title} ({Release Year})"),
		MovieFile:        namingValue(preset.MovieFile, "{Movie Title} ({Release Year}) [{Quality Full}]"),
		EditionSuffix:    namingValue(preset.EditionSuffix, ""),
		SeriesFolder:     namingValue(preset.SeriesFolder, "{Series Title} ({Release Year})"),
		SeasonFolder:     namingValue(preset.SeasonFolder, "Season {season}"),
		EpisodeFile:      namingValue(preset.EpisodeFile, "{Series Title} - S{season:00}E{episode:00}"),
		MultiEpisodeFile: namingValue(preset.MultiEpisodeFile, "{Series Title} - S{season:00}E{episode:00}-E{episodeEnd:00}"),
		SpecialsFolder:   namingValue(preset.SpecialsFolder, "Specials"),
	}, nil
}

type plannedFolder struct {
	Folder       string
	RelativePath string
}

type folderItem struct {
	ID           string
	Kind         string
	Title        string
	Year         *int64
	TmdbID       *int64
	TvdbID       *int64
	IMDBID       *string
	RootFolderID *string
}

var (
	seasonFolderPattern   = regexp.MustCompile(`(?i)^season\s+\d+$`)
	specialsFolderPattern = regexp.MustCompile(`(?i)^specials$`)
)

func (s *Server) plannedItemFolder(ctx context.Context, item folderItem) (plannedFolder, error) {
	if item.RootFolderID == nil || *item.RootFolderID == "" {
		return plannedFolder{}, apierr.BadRequest("This item has no root folder", nil)
	}
	roots, err := s.catalogService().RootFolders(ctx)
	if err != nil {
		return plannedFolder{}, err
	}
	var root *catalog.RootFolder
	for i := range roots {
		if roots[i].ID == *item.RootFolderID {
			root = &roots[i]
			break
		}
	}
	if root == nil {
		return plannedFolder{}, apierr.BadRequest("The item's root folder no longer exists", nil)
	}
	var existingPath string
	var existingSeason sql.NullInt64
	err = s.db.QueryRow(ctx,
		`SELECT path, parsed_season FROM media_files WHERE item_id = ? AND status != 'missing' ORDER BY size DESC LIMIT 1`,
		item.ID).Scan(&existingPath, &existingSeason)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return plannedFolder{}, err
	}
	if err == nil {
		parent := filepath.Dir(existingPath)
		parentName := filepath.Base(parent)
		folder := parent
		if item.Kind != "movie" && (seasonFolderPattern.MatchString(parentName) || specialsFolderPattern.MatchString(parentName)) {
			folder = filepath.Dir(parent)
		}
		prefix := root.Path + string(filepath.Separator)
		relativePath := folder
		if strings.HasPrefix(folder, prefix) {
			relativePath = folder[len(prefix):]
		}
		return plannedFolder{Folder: folder, RelativePath: relativePath}, nil
	}
	namingCfg, err := s.namingConfigFor(ctx, item.RootFolderID)
	if err != nil {
		return plannedFolder{}, err
	}
	nameCtx := naming.Context{
		Title:  item.Title,
		Year:   item.Year,
		TmdbID: item.TmdbID,
		TvdbID: item.TvdbID,
		ImdbID: item.IMDBID,
	}
	var relativePath string
	if item.Kind == "movie" {
		relativePath = naming.PlanMoviePath(nameCtx, namingCfg).Folder
	} else {
		relativePath = naming.PlanSeriesFolder(nameCtx, namingCfg)
	}
	if relativePath == "" {
		return plannedFolder{}, apierr.BadRequest("The root folder's naming preset produced an empty folder name", nil)
	}
	folder := filepath.Join(root.Path, relativePath)
	resolvedRoot, err := filepath.Abs(root.Path)
	if err != nil {
		resolvedRoot = filepath.Clean(root.Path)
	}
	resolvedFolder, err := filepath.Abs(folder)
	if err != nil {
		resolvedFolder = filepath.Clean(folder)
	}
	if resolvedFolder != resolvedRoot {
		rel, relErr := filepath.Rel(resolvedRoot, resolvedFolder)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return plannedFolder{}, apierr.BadRequest("The naming preset produced a folder outside the root folder", nil)
		}
	}
	return plannedFolder{Folder: folder, RelativePath: relativePath}, nil
}

func folderExists(folder string) (bool, error) {
	info, err := os.Stat(folder)
	if err == nil {
		if !info.IsDir() {
			return false, apierr.BadRequest("A file already exists at the expected folder path", nil)
		}
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (s *Server) folderItemFor(ctx context.Context, id string) (folderItem, error) {
	var item folderItem
	var year, tmdb, tvdb sql.NullInt64
	var imdb, root sql.NullString
	err := s.db.QueryRow(ctx,
		`SELECT id, kind, title, year, tmdb_id, tvdb_id, imdb_id, root_folder_id FROM library_items WHERE id = ?`, id).
		Scan(&item.ID, &item.Kind, &item.Title, &year, &tmdb, &tvdb, &imdb, &root)
	if errors.Is(err, sql.ErrNoRows) {
		return item, apierr.NotFound("Library item")
	}
	if err != nil {
		return item, err
	}
	if year.Valid {
		v := year.Int64
		item.Year = &v
	}
	if tmdb.Valid {
		v := tmdb.Int64
		item.TmdbID = &v
	}
	if tvdb.Valid {
		v := tvdb.Int64
		item.TvdbID = &v
	}
	if imdb.Valid {
		v := imdb.String
		item.IMDBID = &v
	}
	if root.Valid {
		v := root.String
		item.RootFolderID = &v
	}
	return item, nil
}

func (s *Server) handleGetLibraryFolder(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	item, err := s.folderItemFor(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	plan, err := s.plannedItemFolder(r.Context(), item)
	if err != nil {
		return err
	}
	exists, err := folderExists(plan.Folder)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":         plan.Folder,
		"relativePath": plan.RelativePath,
		"exists":       exists,
	})
	return nil
}

func (s *Server) handleCreateLibraryFolder(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	item, err := s.folderItemFor(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	plan, err := s.plannedItemFolder(r.Context(), item)
	if err != nil {
		return err
	}
	existed, err := folderExists(plan.Folder)
	if err != nil {
		return err
	}
	if !existed {
		if err := os.MkdirAll(plan.Folder, 0o755); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":         plan.Folder,
		"relativePath": plan.RelativePath,
		"exists":       true,
		"created":      !existed,
	})
	return nil
}
