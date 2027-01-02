package music

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
)

// TrackMatch mirrors TrackMatch.
type TrackMatch struct {
	TrackID   *string `json:"trackId"`
	Ambiguous bool    `json:"ambiguous"`
	Reason    string  `json:"reason"`
}

// MatchOutcome mirrors MatchOutcome.
type MatchOutcome struct {
	Matched      int      `json:"matched"`
	Unresolved   int      `json:"unresolved"`
	Remaining    int      `json:"remaining"`
	Deferred     int      `json:"deferred"`
	ArtistsAdded int      `json:"artistsAdded"`
	AlbumsAdded  int      `json:"albumsAdded"`
	Warnings     []string `json:"warnings"`
}

func trackMatchesFile(track MusicTrack, file ScanFileRow) bool {
	titleA := NormalizeMatchName(StripFeaturedCredit(track.Title))
	titleB := NormalizeMatchName(StripFeaturedCredit(file.TagTitle))
	fullA := NormalizeMatchName(track.Title)
	fullB := NormalizeMatchName(file.TagTitle)
	titlesEqual := fullA == fullB || titleA == titleB || MatchNameEqual(track.Title, file.TagTitle)
	if !titlesEqual {
		return false
	}
	if file.TagDisc != nil && *file.TagDisc != 0 && track.Disc != *file.TagDisc {
		return false
	}
	if file.TagTrack != nil && *file.TagTrack != 0 && track.Number != *file.TagTrack {
		return false
	}
	return true
}

// MatchTrackInAlbum mirrors matchTrackInAlbum.
func MatchTrackInAlbum(tracks []MusicTrack, file ScanFileRow) TrackMatch {
	if len(tracks) == 0 {
		return TrackMatch{Reason: "The album has no tracks loaded."}
	}
	if IsGenuineMusicBrainzID(file.TagMusicbrainzTrack) {
		byID := []MusicTrack{}
		for _, track := range tracks {
			if track.MusicBrainzID == file.TagMusicbrainzTrack {
				byID = append(byID, track)
			}
		}
		if len(byID) == 1 {
			id := byID[0].ID
			return TrackMatch{TrackID: &id}
		}
	}
	if IsGenuineMusicBrainzID(file.TagMusicbrainzRecording) {
		byRecording := []MusicTrack{}
		for _, track := range tracks {
			if track.RecordingID == file.TagMusicbrainzRecording {
				byRecording = append(byRecording, track)
			}
		}
		if len(byRecording) == 1 {
			id := byRecording[0].ID
			return TrackMatch{TrackID: &id}
		}
		if len(byRecording) > 1 {
			byTitle := []MusicTrack{}
			for _, track := range byRecording {
				if trackMatchesFile(track, file) {
					byTitle = append(byTitle, track)
				}
			}
			if len(byTitle) == 1 {
				id := byTitle[0].ID
				return TrackMatch{TrackID: &id}
			}
		}
	}
	if file.TagTrack != nil && *file.TagTrack != 0 {
		discs := map[int]bool{}
		for _, track := range tracks {
			discs[track.Disc] = true
		}
		candidates := []MusicTrack{}
		if file.TagDisc != nil && *file.TagDisc != 0 {
			for _, track := range tracks {
				if track.Disc == *file.TagDisc && track.Number == *file.TagTrack {
					candidates = append(candidates, track)
				}
			}
		} else if len(discs) == 1 {
			for _, track := range tracks {
				if track.Number == *file.TagTrack {
					candidates = append(candidates, track)
				}
			}
		} else {
			for _, track := range tracks {
				if track.Number == *file.TagTrack && trackMatchesFile(track, file) {
					candidates = append(candidates, track)
				}
			}
			if len(candidates) == 0 {
				for _, track := range tracks {
					if track.Number == *file.TagTrack {
						candidates = append(candidates, track)
					}
				}
			}
		}
		if len(candidates) == 1 {
			if file.TagTitle == "" || trackMatchesFile(candidates[0], file) {
				id := candidates[0].ID
				return TrackMatch{TrackID: &id}
			}
		} else if len(candidates) > 1 {
			byTitle := []MusicTrack{}
			for _, track := range candidates {
				if trackMatchesFile(track, file) {
					byTitle = append(byTitle, track)
				}
			}
			if len(byTitle) == 1 {
				id := byTitle[0].ID
				return TrackMatch{TrackID: &id}
			}
			if len(byTitle) > 1 {
				return TrackMatch{Ambiguous: true, Reason: "Several tracks share this disc, number and title."}
			}
			return TrackMatch{Ambiguous: true, Reason: "Several tracks share this disc and number."}
		}
	}
	if file.TagTitle != "" {
		exact := []MusicTrack{}
		for _, track := range tracks {
			if NormalizeMatchName(track.Title) == NormalizeMatchName(file.TagTitle) {
				exact = append(exact, track)
			}
		}
		if len(exact) == 1 {
			id := exact[0].ID
			return TrackMatch{TrackID: &id}
		}
		if len(exact) > 1 {
			return TrackMatch{Ambiguous: true, Reason: "Several tracks in the album have this exact title."}
		}
		stripped := []MusicTrack{}
		for _, track := range tracks {
			if trackMatchesFile(track, file) {
				stripped = append(stripped, track)
			}
		}
		if len(stripped) == 1 {
			id := stripped[0].ID
			return TrackMatch{TrackID: &id}
		}
		if len(stripped) > 1 {
			return TrackMatch{Ambiguous: true, Reason: "Several tracks match this title with/without featured credits."}
		}
		edition := EditionlessTitleKey(file.TagTitle)
		if edition != "" {
			byEdition := []MusicTrack{}
			for _, track := range tracks {
				key := NormalizeMatchName(track.Title)
				if key == edition || EditionlessTitleKey(track.Title) == edition {
					byEdition = append(byEdition, track)
				}
			}
			if len(byEdition) == 1 {
				id := byEdition[0].ID
				return TrackMatch{TrackID: &id}
			}
		}
	}
	return TrackMatch{Reason: "No track in the album matches these tags."}
}

// MusicMatcher mirrors MusicMatcher.
type MusicMatcher struct {
	DB      *db.Raw
	Catalog *MusicCatalog
	Brainz  *MusicBrainzClient
	Logger  *slog.Logger
}

// NewMusicMatcher creates a matcher.
func NewMusicMatcher(raw *db.Raw, catalog *MusicCatalog, brainz *MusicBrainzClient, logger *slog.Logger) *MusicMatcher {
	return &MusicMatcher{DB: raw, Catalog: catalog, Brainz: brainz, Logger: logger}
}

// ArtistMatchResult is returned by MatchLocalArtist.
type ArtistMatchResult struct {
	Matched       bool   `json:"matched"`
	AlbumsLinked  int    `json:"albumsLinked"`
	Message       string `json:"message"`
	MusicBrainzID string `json:"musicbrainzId"`
}

// MatchLocalArtist mirrors matchLocalArtist.
func (m *MusicMatcher) MatchLocalArtist(ctx context.Context, artistID string) (ArtistMatchResult, error) {
	row, err := queryMapOne(ctx, m.DB, `SELECT * FROM music_artists WHERE id = ?`, artistID)
	if err != nil {
		return ArtistMatchResult{}, err
	}
	if row == nil {
		return ArtistMatchResult{Message: "Artist not found."}, nil
	}
	currentMbid := valString(row, "musicbrainz_id")
	if IsGenuineMusicBrainzID(currentMbid) {
		return ArtistMatchResult{Matched: true, Message: "This artist is already linked to MusicBrainz.", MusicBrainzID: currentMbid}, nil
	}
	artistName := strings.TrimSpace(valString(row, "name"))
	targetKey := NormalizeArtistName(artistName, nil)
	if artistName == "" || targetKey == "" {
		return ArtistMatchResult{Message: "The artist has no usable name to match."}, nil
	}
	matches := []MbArtist{}
	seen := map[string]bool{}
	query := `artist:"` + strings.ReplaceAll(artistName, `"`, "") + `"`
	for page := 1; page <= 3; page++ {
		result, err := m.Brainz.SearchArtists(ctx, query, page, 25)
		if err != nil {
			return ArtistMatchResult{}, err
		}
		for _, candidate := range result.Artists {
			if candidate.ID != "" && !seen[candidate.ID] && NormalizeArtistName(candidate.Name, nil) == targetKey {
				seen[candidate.ID] = true
				matches = append(matches, candidate)
			}
		}
		if len(result.Artists) < 25 {
			break
		}
	}
	if len(matches) == 0 {
		return ArtistMatchResult{Message: `MusicBrainz has no artist named "` + artistName + `".`}, nil
	}
	localAlbums, err := queryMaps(ctx, m.DB, `SELECT * FROM music_albums WHERE artist_id = ?`, artistID)
	if err != nil {
		return ArtistMatchResult{}, err
	}
	localTitleKeys := map[string]bool{}
	for _, album := range localAlbums {
		title := valString(album, "title")
		if key := NormalizeMatchName(title); key != "" {
			localTitleKeys[key] = true
		}
		if edition := EditionlessTitleKey(title); edition != "" {
			localTitleKeys[edition] = true
		}
	}
	var chosen *MbArtist
	var releases []MbAlbum
	if len(matches) == 1 {
		c := matches[0]
		chosen = &c
	} else {
		bestScore := 0
		tied := false
		limit := len(matches)
		if limit > 4 {
			limit = 4
		}
		for i := 0; i < limit; i++ {
			candidate := matches[i]
			candidateReleases, err := m.Brainz.GetArtistReleaseGroups(ctx, candidate.ID)
			if err != nil {
				return ArtistMatchResult{}, err
			}
			score := 0
			for _, release := range candidateReleases {
				key := NormalizeMatchName(release.Title)
				edition := EditionlessTitleKey(release.Title)
				if (key != "" && localTitleKeys[key]) || (edition != "" && localTitleKeys[edition]) {
					score++
				}
			}
			if score > bestScore {
				bestScore = score
				c := candidate
				chosen = &c
				releases = candidateReleases
				tied = false
			} else if score == bestScore && score > 0 {
				tied = true
			}
		}
		if chosen == nil || bestScore == 0 || tied {
			names := []string{}
			for i := 0; i < limit; i++ {
				name := matches[i].Name
				if matches[i].Disambiguation != "" {
					name += " (" + matches[i].Disambiguation + ")"
				}
				names = append(names, name)
			}
			return ArtistMatchResult{Message: `MusicBrainz has ` + itoa(len(matches)) + ` matching artists (` + strings.Join(names, ", ") + `); disambiguate them before linking.`}, nil
		}
	}
	conflict, err := queryMapOne(ctx, m.DB, `SELECT id FROM music_artists WHERE musicbrainz_id = ? AND id != ?`, chosen.ID, artistID)
	if err != nil {
		return ArtistMatchResult{}, err
	}
	if conflict != nil {
		return ArtistMatchResult{Message: `MusicBrainz artist ` + chosen.Name + ` is already in the catalog as a separate artist.`, MusicBrainzID: chosen.ID}, nil
	}
	full, err := m.Brainz.GetArtist(ctx, chosen.ID)
	if err != nil {
		return ArtistMatchResult{}, err
	}
	if full == nil {
		full = chosen
	}
	if releases == nil {
		releases, err = m.Brainz.GetArtistReleaseGroups(ctx, chosen.ID)
		if err != nil {
			return ArtistMatchResult{}, err
		}
	}
	now := nowMs()
	sortName := full.SortName
	if sortName == "" {
		sortName = full.Name
	}
	if _, err := m.DB.Exec(ctx,
		`UPDATE music_artists SET musicbrainz_id = ?, name = ?, sort_name = ?, disambiguation = ?, country = ?, artist_type = ?, overview = ?, image_url = COALESCE(NULLIF(image_url, ''), ?), updated_at = ? WHERE id = ?`,
		full.ID, full.Name, sortName, full.Disambiguation, full.Country, full.Type, full.Overview, full.ImageURL, now, artistID); err != nil {
		return ArtistMatchResult{}, err
	}
	albumsLinked := 0
	for _, albumRow := range localAlbums {
		albumID := valString(albumRow, "id")
		currentAlbumMbid := valString(albumRow, "musicbrainz_id")
		var release *MbAlbum
		if currentAlbumMbid != "" {
			for i := range releases {
				if releases[i].MusicBrainzID == currentAlbumMbid {
					r := releases[i]
					release = &r
					break
				}
			}
		}
		if release == nil {
			title := valString(albumRow, "title")
			titleKey := NormalizeMatchName(title)
			editionKey := EditionlessTitleKey(title)
			candidates := []MbAlbum{}
			for _, entry := range releases {
				key := NormalizeMatchName(entry.Title)
				if key == "" || titleKey == "" {
					continue
				}
				if key == titleKey || (editionKey != "" && (key == editionKey || EditionlessTitleKey(entry.Title) == titleKey)) {
					candidates = append(candidates, entry)
				}
			}
			if len(candidates) > 1 && albumRow["year"] != nil {
				year := anyInt(albumRow["year"])
				byYear := []MbAlbum{}
				for _, entry := range candidates {
					if entry.Year != nil && *entry.Year == year {
						byYear = append(byYear, entry)
					}
				}
				if len(byYear) > 0 {
					candidates = byYear
				}
			}
			if len(candidates) == 1 {
				r := candidates[0]
				release = &r
			}
		}
		if release == nil {
			continue
		}
		duplicate := false
		for _, other := range localAlbums {
			if valString(other, "id") != albumID && valString(other, "musicbrainz_id") == release.MusicBrainzID {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		if _, err := m.DB.Exec(ctx,
			`UPDATE music_albums SET musicbrainz_id = ?, title = ?, primary_type = ?, secondary_types = ?, year = ?, release_date = ?, cover_url = COALESCE(NULLIF(cover_url, ''), ?), updated_at = ? WHERE id = ?`,
			release.MusicBrainzID, release.Title, release.PrimaryType, release.SecondaryTypes, release.Year, release.ReleaseDate, release.CoverURL, now, albumID); err != nil {
			return ArtistMatchResult{}, err
		}
		albumsLinked++
	}
	message := `Matched to MusicBrainz as ` + full.Name
	if full.Disambiguation != "" {
		message += ` (` + full.Disambiguation + `)`
	}
	if albumsLinked > 0 {
		word := "albums"
		if albumsLinked == 1 {
			word = "album"
		}
		message += "; linked " + itoa(albumsLinked) + " catalog " + word
	}
	message += "."
	return ArtistMatchResult{Matched: true, AlbumsLinked: albumsLinked, Message: message, MusicBrainzID: full.ID}, nil
}

func itoa(n int) string { return anyToString(int64(n)) }

type savedAlbum struct {
	AlbumID  string
	ArtistID string
}

// FindSavedAlbum mirrors findSavedAlbum.
func (m *MusicMatcher) FindSavedAlbum(ctx context.Context, file ScanFileRow) (*savedAlbum, error) {
	rg := file.TagMusicbrainzReleaseGroup
	if IsGenuineMusicBrainzID(rg) {
		row, err := queryMapOne(ctx, m.DB, `SELECT id, artist_id FROM music_albums WHERE musicbrainz_id = ? LIMIT 1`, rg)
		if err != nil {
			return nil, err
		}
		if row != nil {
			return &savedAlbum{AlbumID: valString(row, "id"), ArtistID: valString(row, "artist_id")}, nil
		}
	}
	artistName := firstNonEmpty(file.TagAlbumArtist, file.TagArtist)
	albumTitle := file.TagAlbum
	if artistName == "" || albumTitle == "" {
		return nil, nil
	}
	rows, err := queryMaps(ctx, m.DB,
		`SELECT al.id, al.artist_id, al.title, al.musicbrainz_id, a.name AS artist_name
		 FROM music_albums al JOIN music_artists a ON a.id = al.artist_id`)
	if err != nil {
		return nil, err
	}
	titleKey := NormalizeMatchName(albumTitle)
	matches := []map[string]any{}
	for _, row := range rows {
		rowTitle := valString(row, "title")
		if NormalizeMatchName(rowTitle) != titleKey && EditionlessTitleKey(rowTitle) != titleKey {
			continue
		}
		if ArtistNamesEqual(valString(row, "artist_name"), artistName, nil) {
			matches = append(matches, row)
		}
	}
	if len(matches) == 1 {
		return &savedAlbum{AlbumID: valString(matches[0], "id"), ArtistID: valString(matches[0], "artist_id")}, nil
	}
	if len(matches) > 1 {
		artistExact := []map[string]any{}
		for _, row := range matches {
			if NormalizeArtistName(valString(row, "artist_name"), nil) == NormalizeArtistName(artistName, nil) {
				artistExact = append(artistExact, row)
			}
		}
		if len(artistExact) == 1 {
			return &savedAlbum{AlbumID: valString(artistExact[0], "id"), ArtistID: valString(artistExact[0], "artist_id")}, nil
		}
		type counted struct {
			row   map[string]any
			count int
		}
		withFiles := make([]counted, 0, len(matches))
		for _, row := range matches {
			countRow, err := queryMapOne(ctx, m.DB, `SELECT COUNT(*) AS n FROM music_files WHERE album_id = ?`, valString(row, "id"))
			if err != nil {
				return nil, err
			}
			count := 0
			if countRow != nil {
				count = rowInt(countRow, "n")
			}
			withFiles = append(withFiles, counted{row: row, count: count})
		}
		sort.SliceStable(withFiles, func(i, j int) bool { return withFiles[i].count > withFiles[j].count })
		if len(withFiles) > 0 && withFiles[0].count > 0 && (len(withFiles) == 1 || withFiles[0].count > withFiles[1].count) {
			return &savedAlbum{AlbumID: valString(withFiles[0].row, "id"), ArtistID: valString(withFiles[0].row, "artist_id")}, nil
		}
	}
	return nil, nil
}

type matchedIdentity struct {
	ArtistID string
	AlbumID  string
	TrackID  string
}

// MatchLocally mirrors matchLocally.
func (m *MusicMatcher) MatchLocally(ctx context.Context, file ScanFileRow) (*matchedIdentity, error) {
	saved, err := m.FindSavedAlbum(ctx, file)
	if err != nil {
		return nil, err
	}
	if saved != nil {
		trackRows, err := queryMaps(ctx, m.DB, `SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc, number, id`, saved.AlbumID)
		if err != nil {
			return nil, err
		}
		tracks := make([]MusicTrack, 0, len(trackRows))
		for _, row := range trackRows {
			tracks = append(tracks, mapTrack(row))
		}
		if len(tracks) > 0 {
			match := MatchTrackInAlbum(tracks, file)
			if match.TrackID != nil {
				return &matchedIdentity{ArtistID: saved.ArtistID, AlbumID: saved.AlbumID, TrackID: *match.TrackID}, nil
			}
		}
	}
	artistName := firstNonEmpty(file.TagAlbumArtist, file.TagArtist)
	if artistName != "" && file.TagAlbum != "" && file.TagTitle != "" && file.TagTrack != nil && *file.TagTrack > 0 {
		disc := 1
		if file.TagDisc != nil && *file.TagDisc > 0 {
			disc = *file.TagDisc
		}
		input := LocalTrackIdentityInput{
			ArtistName: file.TagArtist, AlbumArtist: artistName, AlbumTitle: file.TagAlbum, Title: file.TagTitle,
			Disc: disc, Number: *file.TagTrack, DurationMs: file.DurationMs, Year: file.TagYear,
			MusicbrainzArtistID: file.TagMusicbrainzArtist,
			ReleaseGroupMbID: func() string {
				if IsGenuineMusicBrainzID(file.TagMusicbrainzReleaseGroup) {
					return file.TagMusicbrainzReleaseGroup
				}
				return ""
			}(),
			MusicbrainzAlbumID: func() string {
				if IsGenuineMusicBrainzID(file.TagMusicbrainzAlbum) {
					return file.TagMusicbrainzAlbum
				}
				return ""
			}(),
			MusicbrainzTrackID: func() string {
				if IsGenuineMusicBrainzID(file.TagMusicbrainzTrack) {
					return file.TagMusicbrainzTrack
				}
				return ""
			}(),
			RecordingID: file.TagMusicbrainzRecording,
		}
		if input.ArtistName == "" {
			input.ArtistName = artistName
		}
		artist, album, track, err := m.Catalog.EnsureLocalTrackFromTags(ctx, input, false)
		if err == nil {
			return &matchedIdentity{ArtistID: artist.ID, AlbumID: album.ID, TrackID: track.ID}, nil
		}
		var apiErr *apierr.Error
		if errors.As(err, &apiErr) && apiErr.Code == "music_local_track" && (file.TagDisc == nil || *file.TagDisc == 0) && file.TagAlbum != "" {
			input.Disc = 1
			input.Number = 0
			input.MusicbrainzArtistID = ""
			input.ReleaseGroupMbID = ""
			input.MusicbrainzAlbumID = ""
			input.MusicbrainzTrackID = ""
			input.RecordingID = ""
			artist, album, track, retryErr := m.Catalog.EnsureLocalTrackFromTags(ctx, input, true)
			if retryErr == nil {
				return &matchedIdentity{ArtistID: artist.ID, AlbumID: album.ID, TrackID: track.ID}, nil
			}
			return nil, nil
		}
		if errors.As(err, &apiErr) && apiErr.Code == "music_local_track" {
			return nil, nil
		}
		return nil, err
	}
	return nil, nil
}

// DiscoverForFile mirrors discoverForFile.
func (m *MusicMatcher) DiscoverForFile(ctx context.Context, file ScanFileRow) (*matchedIdentity, error) {
	releaseGroupID := ""
	if IsGenuineMusicBrainzID(file.TagMusicbrainzReleaseGroup) {
		releaseGroupID = file.TagMusicbrainzReleaseGroup
	}
	var album *MbAlbum
	artistName := firstNonEmpty(file.TagAlbumArtist, file.TagArtist)
	try := func() (*matchedIdentity, error) {
		if releaseGroupID != "" {
			result, err := m.Brainz.GetReleaseGroup(ctx, releaseGroupID)
			if err != nil {
				return nil, err
			}
			if result != nil {
				cb := result.Album
				album = &cb
				if result.Artist != nil {
					artistName = firstNonEmpty(result.Artist.Name, artistName)
					if _, _, err := m.Catalog.ResolveArtist(ctx, *result.Artist, nil); err != nil {
						return nil, err
					}
				}
			}
		}
		if album == nil {
			if artistName == "" || file.TagAlbum == "" {
				return nil, nil
			}
			artistKey := NormalizeArtistName(artistName, nil)
			var artistMatch *struct{ ID, Name string }
			query := `artist:"` + strings.ReplaceAll(artistName, `"`, "") + `"`
			for page := 1; page <= 5 && artistMatch == nil; page++ {
				pageResult, err := m.Brainz.SearchArtists(ctx, query, page, 25)
				if err != nil {
					return nil, err
				}
				exact := []MbArtist{}
				for _, candidate := range pageResult.Artists {
					if NormalizeArtistName(candidate.Name, nil) == artistKey {
						exact = append(exact, candidate)
					}
				}
				if len(exact) == 1 {
					artistMatch = &struct{ ID, Name string }{ID: exact[0].ID, Name: exact[0].Name}
				} else if len(exact) > 1 {
					return nil, nil
				}
				if len(pageResult.Artists) < 25 {
					break
				}
			}
			artistMBID := ""
			if IsGenuineMusicBrainzID(file.TagMusicbrainzArtist) {
				artistMBID = file.TagMusicbrainzArtist
			}
			lookupID := artistMBID
			if lookupID == "" && artistMatch != nil {
				lookupID = artistMatch.ID
			}
			if lookupID == "" {
				return nil, nil
			}
			releases, err := m.Brainz.GetArtistReleaseGroups(ctx, lookupID)
			if err != nil {
				return nil, err
			}
			titleKey := NormalizeMatchName(file.TagAlbum)
			exact := []MbAlbum{}
			for _, release := range releases {
				if NormalizeMatchName(release.Title) == titleKey {
					exact = append(exact, release)
				}
			}
			if len(exact) > 1 && file.TagYear != nil {
				byYear := []MbAlbum{}
				for _, release := range exact {
					if release.Year != nil && *release.Year == *file.TagYear {
						byYear = append(byYear, release)
					}
				}
				if len(byYear) >= 1 {
					exact = byYear
				}
			}
			if len(exact) != 1 {
				return nil, nil
			}
			cb := exact[0]
			album = &cb
		}
		if album == nil {
			return nil, nil
		}
		var mbArtist *MbArtist
		if album.ArtistID != "" {
			var err error
			mbArtist, err = m.Brainz.GetArtist(ctx, album.ArtistID)
			if err != nil {
				return nil, err
			}
		}
		tracks, err := m.Brainz.GetReleaseGroupTracks(ctx, album.MusicBrainzID)
		if err != nil {
			return nil, err
		}
		if len(tracks) == 0 {
			return nil, nil
		}
		var artistRow MusicArtist
		if mbArtist != nil {
			artistRow, _, err = m.Catalog.AddArtistFromMusicBrainz(ctx, *mbArtist, nil)
		} else {
			artistRow, err = m.Catalog.FindOrCreateLocalArtist(ctx, firstNonEmpty(artistName, album.ArtistName, "Unknown Artist"), album.ArtistID, "", nil)
		}
		if err != nil {
			return nil, err
		}
		savedAlbum, _, err := m.Catalog.AddAlbumFromMusicBrainz(ctx, artistRow, *album, tracks, nil)
		if err != nil {
			return nil, err
		}
		savedTrackRows, err := queryMaps(ctx, m.DB, `SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc, number, id`, savedAlbum.ID)
		if err != nil {
			return nil, err
		}
		savedTracks := make([]MusicTrack, 0, len(savedTrackRows))
		for _, row := range savedTrackRows {
			savedTracks = append(savedTracks, mapTrack(row))
		}
		chosen := MatchTrackInAlbum(savedTracks, file)
		if chosen.TrackID == nil {
			title := StripFeaturedCredit(file.TagTitle)
			searchArtist := firstNonEmpty(derefString(PrimaryArtistName(file.TagArtist)), file.TagArtist, artistName)
			if title != "" && searchArtist != "" {
				query := `recording:"` + strings.ReplaceAll(title, `"`, "") + `" AND artist:"` + strings.ReplaceAll(searchArtist, `"`, "") + `"`
				hits, err := m.Brainz.SearchRecordings(ctx, query, 25)
				if err != nil {
					return nil, err
				}
				type scored struct {
					hit   MbRecordingHit
					score float64
				}
				ranked := make([]scored, 0, len(hits))
				for _, hit := range hits {
					score := 0.0
					if ArtistNamesEqual(hit.Artist, firstNonEmpty(file.TagArtist, artistName), nil) {
						score += 0.45
					}
					if MatchNameEqual(hit.Title, title) || NormalizeMatchName(hit.Title) == NormalizeMatchName(title) {
						score += 0.45
					}
					if hit.DurationMs > 0 && file.DurationMs > 0 {
						tolerance := float64(file.DurationMs) * 0.03
						if tolerance < 2000 {
							tolerance = 2000
						}
						diff := float64(hit.DurationMs - file.DurationMs)
						if diff < 0 {
							diff = -diff
						}
						if diff <= tolerance {
							score += 0.1
						}
					}
					ranked = append(ranked, scored{hit: hit, score: score})
				}
				sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
				if len(ranked) > 0 && ranked[0].score >= 0.85 && (len(ranked) == 1 || ranked[1].score < ranked[0].score) {
					for _, track := range savedTracks {
						if track.RecordingID == ranked[0].hit.RecordingID {
							id := track.ID
							chosen.TrackID = &id
							break
						}
					}
				}
			}
		}
		if chosen.TrackID == nil {
			return nil, nil
		}
		return &matchedIdentity{ArtistID: artistRow.ID, AlbumID: savedAlbum.ID, TrackID: *chosen.TrackID}, nil
	}
	identity, err := try()
	if err != nil {
		var mbErr *MusicBrainzError
		if errors.As(err, &mbErr) {
			return nil, err
		}
		if m.Logger != nil {
			m.Logger.Warn("music discovery failed", "err", err, "relativePath", file.RelativePath)
		}
		return nil, nil
	}
	return identity, nil
}

func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// MatchScanFilesOpts mirrors options to matchScanFiles.
type MatchScanFilesOpts struct {
	FileIDs           []string
	All               bool
	ProviderDiscovery bool
	Limit             int
	OnProgress        func(done int)
}

// MatchScanFiles mirrors matchScanFiles.
func (m *MusicMatcher) MatchScanFiles(ctx context.Context, scanID string, opts MatchScanFilesOpts) (MatchOutcome, error) {
	rows, err := queryMaps(ctx, m.DB, `SELECT * FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved' ORDER BY relative_path ASC`, scanID)
	if err != nil {
		return MatchOutcome{}, err
	}
	files := make([]ScanFileRow, 0, len(rows))
	for _, row := range rows {
		files = append(files, mapScanFileRow(row))
	}
	if len(opts.FileIDs) > 0 {
		allowed := map[string]bool{}
		for _, id := range opts.FileIDs {
			allowed[id] = true
		}
		filtered := files[:0]
		for _, file := range files {
			if allowed[file.ID] {
				filtered = append(filtered, file)
			}
		}
		files = filtered
	}
	limit := opts.Limit
	if limit == 0 {
		limit = 500
	}
	deferred := len(files) - limit
	if deferred < 0 {
		deferred = 0
	}
	if len(files) > limit {
		files = files[:limit]
	}
	outcome := MatchOutcome{Deferred: deferred, Warnings: []string{}}
	done := 0
	for _, file := range files {
		var result *matchedIdentity
		reason := "No saved catalog album or complete tags match this file."
		var runErr error
		if ctx.Err() != nil {
			break
		}
		result, runErr = m.MatchLocally(ctx, file)
		if runErr == nil && result == nil && opts.ProviderDiscovery {
			result, runErr = m.DiscoverForFile(ctx, file)
			if runErr == nil && result == nil {
				reason = "MusicBrainz discovery found no unique matching album."
			}
		}
		if runErr != nil {
			var mbErr *MusicBrainzError
			if errors.As(runErr, &mbErr) && mbErr.Code == "music_rate_limited" {
				outcome.Warnings = append(outcome.Warnings, mbErr.Message)
				break
			}
			var apiErr *apierr.Error
			if errors.As(runErr, &apiErr) {
				reason = apiErr.Message
			} else {
				reason = runErr.Error()
			}
		}
		if result != nil {
			if _, err := m.DB.Exec(ctx,
				`UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', ambiguous = 0, error = '', updated_at = ? WHERE id = ?`,
				result.ArtistID, result.AlbumID, result.TrackID, nowMs(), file.ID); err != nil {
				return outcome, err
			}
			outcome.Matched++
		} else {
			if len(reason) > 500 {
				reason = reason[:500]
			}
			if _, err := m.DB.Exec(ctx, `UPDATE music_scan_files SET state = 'unresolved', error = ?, updated_at = ? WHERE id = ?`, reason, nowMs(), file.ID); err != nil {
				return outcome, err
			}
		}
		done++
		if opts.OnProgress != nil {
			opts.OnProgress(done)
		}
	}
	remaining, err := queryMapOne(ctx, m.DB, `SELECT COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved'`, scanID)
	if err != nil {
		return outcome, err
	}
	if remaining != nil {
		outcome.Remaining = rowInt(remaining, "n")
	}
	return outcome, nil
}

var _ = http.StatusOK
