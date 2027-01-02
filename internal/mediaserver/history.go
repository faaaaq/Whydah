package mediaserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/ids"
)

var fractionTrim = regexp.MustCompile(`(\.\d{3})\d+`)

func parseMediaDate(value string) (int64, bool) {
	if strings.TrimSpace(value) == "" {
		return 0, false
	}
	normalized := fractionTrim.ReplaceAllString(strings.TrimSpace(value), "$1")
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999Z0700", "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, normalized); err == nil {
			return parsed.UnixMilli(), true
		}
	}
	return 0, false
}

func parseProviderID(maps map[string]string, keys ...string) int {
	for _, key := range keys {
		if value, ok := maps[key]; ok && value != "" {
			if parsed, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				return parsed
			}
		}
	}
	return 0
}

func providerIDsLower(raw map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range raw {
		out[strings.ToLower(key)] = value
	}
	return out
}

func durationMsFromTicks(ticks *int64) any {
	if ticks == nil || *ticks == 0 {
		return nil
	}
	return int64(math.Round(float64(*ticks) / 10000))
}

func nullableUserID(userMap map[string]string, keys ...string) any {
	for _, key := range keys {
		if key == "" {
			continue
		}
		if value, ok := userMap[key]; ok && value != "" {
			return value
		}
	}
	return nil
}

func (s *Service) connectionList(ctx context.Context, payloadID string) ([]connection, error) {
	query := `SELECT id, provider, name, url, resolve_ip, token_enc, share_watched FROM media_server_connections WHERE enabled = 1`
	args := []any{}
	if payloadID != "" {
		query += " AND id = ?"
		args = append(args, payloadID)
	}
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []connection{}
	for rows.Next() {
		var conn connection
		var resolveIP, tokenEnc sql.NullString
		var share int64
		if err := rows.Scan(&conn.ID, &conn.Provider, &conn.Name, &conn.URL, &resolveIP, &tokenEnc, &share); err != nil {
			return nil, err
		}
		if resolveIP.Valid {
			value := resolveIP.String
			conn.ResolveIP = &value
		}
		if tokenEnc.Valid {
			value := tokenEnc.String
			conn.TokenEnc = &value
		}
		conn.ShareWatched = share != 0
		out = append(out, conn)
	}
	return out, rows.Err()
}

func (s *Service) libraryForIDs(ctx context.Context, tmdb, tvdb int) *string {
	if tmdb != 0 {
		var id string
		if err := s.db.QueryRow(ctx, `SELECT id FROM library_items WHERE tmdb_id = ? LIMIT 1`, tmdb).Scan(&id); err == nil {
			return &id
		}
	}
	if tvdb != 0 {
		var id string
		if err := s.db.QueryRow(ctx, `SELECT id FROM library_items WHERE tvdb_id = ? LIMIT 1`, tvdb).Scan(&id); err == nil {
			return &id
		}
	}
	return nil
}

func (s *Service) episodeID(ctx context.Context, itemID string, season, episode int) any {
	var id string
	if err := s.db.QueryRow(ctx,
		`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
		itemID, season, episode).Scan(&id); err == nil {
		return id
	}
	return nil
}

type embyPlayedItem struct {
	ID                string            `json:"Id"`
	Type              string            `json:"Type"`
	SeriesID          string            `json:"SeriesId"`
	IndexNumber       *int              `json:"IndexNumber"`
	ParentIndexNumber *int              `json:"ParentIndexNumber"`
	RunTimeTicks      *int64            `json:"RunTimeTicks"`
	ProviderIDs       map[string]string `json:"ProviderIds"`
	UserData          *struct {
		LastPlayedDate *string `json:"LastPlayedDate"`
	} `json:"UserData"`
}

// SyncHistory mirrors the watch.sync job handler: pull watched history from
// Plex/Emby/Jellyfin connections.
func (s *Service) SyncHistory(ctx context.Context, connectionID *string) (int, error) {
	filter := ""
	if connectionID != nil {
		filter = *connectionID
	}
	connections, err := s.connectionList(ctx, filter)
	if err != nil {
		return 0, err
	}
	recorded := 0
	for _, conn := range connections {
		token := s.decryptToken(conn.TokenEnc)
		base := trimBase(conn.URL)
		resolveIP := ""
		if conn.ResolveIP != nil {
			resolveIP = *conn.ResolveIP
		}
		var userMapJSON sql.NullString
		_ = s.db.QueryRow(ctx, `SELECT user_map_json FROM media_server_connections WHERE id = ?`, conn.ID).Scan(&userMapJSON)
		userMap := s.parseUserMap(userMapJSON)
		count, err := func() (int, error) {
			count := 0
			if conn.Provider == "jellyfin" || conn.Provider == "emby" {
				headers := map[string]string{"x-emby-token": token}
				usersRes, err := Get(ctx, fmt.Sprintf("%s/Users?api_key=%s", base, url.QueryEscape(token)), resolveIP, headers)
				if err != nil {
					return 0, err
				}
				if !usersRes.OK {
					return 0, nil
				}
				var users []struct {
					ID   string `json:"Id"`
					Name string `json:"Name"`
				}
				_ = usersRes.JSON(&users)
				for _, user := range users {
					itemsURL := fmt.Sprintf("%s/Users/%s/Items?Recursive=true&Filters=IsPlayed&IncludeItemTypes=Movie,Episode&Fields=ProviderIds,UserData&SortBy=DatePlayed&SortOrder=Descending&Limit=2000&api_key=%s",
						base, url.PathEscape(user.ID), url.QueryEscape(token))
					itemsRes, err := Get(ctx, itemsURL, resolveIP, headers)
					if err != nil {
						return count, err
					}
					if !itemsRes.OK {
						continue
					}
					var data struct {
						Items []embyPlayedItem `json:"Items"`
					}
					_ = itemsRes.JSON(&data)
					seriesURL := fmt.Sprintf("%s/Users/%s/Items?Recursive=true&IncludeItemTypes=Series&Fields=ProviderIds&Limit=5000&api_key=%s",
						base, url.PathEscape(user.ID), url.QueryEscape(token))
					seriesMap := map[string]map[string]string{}
					if seriesRes, err := Get(ctx, seriesURL, resolveIP, headers); err == nil && seriesRes.OK {
						var seriesData struct {
							Items []struct {
								ID          string            `json:"Id"`
								ProviderIDs map[string]string `json:"ProviderIds"`
							} `json:"Items"`
						}
						_ = seriesRes.JSON(&seriesData)
						for _, series := range seriesData.Items {
							seriesMap[series.ID] = series.ProviderIDs
						}
					}
					observedAt := s.now()
					known := map[string]bool{}
					knownRows, _ := s.db.Query(ctx, `SELECT provider_item_id FROM watch_history WHERE connection_id = ? AND provider_item_id LIKE ?`, conn.ID, user.ID+":%")
					if knownRows != nil {
						for knownRows.Next() {
							var providerItemID string
							if err := knownRows.Scan(&providerItemID); err == nil {
								known[providerItemID] = true
							}
						}
						knownRows.Close()
					}
					played := data.Items
					playedDates := map[string]int64{}
					unknown := []embyPlayedItem{}
					for _, item := range played {
						hasDate := item.UserData != nil && item.UserData.LastPlayedDate != nil && *item.UserData.LastPlayedDate != ""
						if !known[user.ID+":"+item.ID] && !hasDate {
							unknown = append(unknown, item)
						}
					}
					for i := 0; i < len(unknown); i += 6 {
						end := i + 6
						if end > len(unknown) {
							end = len(unknown)
						}
						var mu sync.Mutex
						var wg sync.WaitGroup
						for _, item := range unknown[i:end] {
							wg.Add(1)
							go func(item embyPlayedItem) {
								defer wg.Done()
								detailURL := fmt.Sprintf("%s/Users/%s/Items/%s?api_key=%s", base, url.PathEscape(user.ID), url.PathEscape(item.ID), url.QueryEscape(token))
								detailRes, err := Get(ctx, detailURL, resolveIP, headers)
								if err != nil || !detailRes.OK {
									return
								}
								var detail struct {
									UserData struct {
										LastPlayedDate *string `json:"LastPlayedDate"`
									} `json:"UserData"`
								}
								if detailRes.JSON(&detail) != nil || detail.UserData.LastPlayedDate == nil {
									return
								}
								if parsed, ok := parseMediaDate(*detail.UserData.LastPlayedDate); ok {
									mu.Lock()
									playedDates[item.ID] = parsed
									mu.Unlock()
								}
							}(item)
						}
						wg.Wait()
					}
					for index, item := range played {
						var providerIDs map[string]string
						if item.Type == "Episode" && item.SeriesID != "" && seriesMap[item.SeriesID] != nil {
							providerIDs = seriesMap[item.SeriesID]
						} else {
							providerIDs = item.ProviderIDs
						}
						lower := providerIDsLower(providerIDs)
						tmdb := parseProviderID(lower, "tmdb", "tmdbid")
						tvdb := parseProviderID(lower, "tvdb", "tvdbid")
						if tmdb == 0 && tvdb == 0 {
							continue
						}
						libraryID := s.libraryForIDs(ctx, tmdb, tvdb)
						if libraryID == nil {
							continue
						}
						var episodeID any
						if item.Type == "Episode" && item.IndexNumber != nil && item.ParentIndexNumber != nil {
							episodeID = s.episodeID(ctx, *libraryID, *item.ParentIndexNumber, *item.IndexNumber)
						}
						watchedAt := int64(0)
						hasWatched := false
						if item.UserData != nil && item.UserData.LastPlayedDate != nil {
							if parsed, ok := parseMediaDate(*item.UserData.LastPlayedDate); ok {
								watchedAt, hasWatched = parsed, true
							}
						}
						if !hasWatched {
							if parsed, ok := playedDates[item.ID]; ok {
								watchedAt, hasWatched = parsed, true
							}
						}
						if !hasWatched {
							watchedAt = observedAt - int64(index)
						}
						mappedUser := nullableUserID(userMap, user.Name, user.ID)
						duration := durationMsFromTicks(item.RunTimeTicks)
						if _, err := s.db.Exec(ctx,
							`INSERT INTO watch_history (id, connection_id, provider_user, user_id, item_id, episode_id, provider_item_id, watched_at, completed, duration_ms, state, last_seen_at)
							 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, 'completed', ?)
							 ON CONFLICT(connection_id, provider_item_id) DO UPDATE SET watched_at = watch_history.watched_at, item_id = excluded.item_id, episode_id = excluded.episode_id,
							   user_id = COALESCE(excluded.user_id, watch_history.user_id), duration_ms = COALESCE(excluded.duration_ms, watch_history.duration_ms),
							   state = 'completed', last_seen_at = excluded.last_seen_at`,
							ids.NewULID(), conn.ID, user.Name, mappedUser, *libraryID, episodeID, user.ID+":"+item.ID, watchedAt, duration, watchedAt); err != nil {
							return count, err
						}
						count++
					}
				}
			} else if conn.Provider == "plex" {
				sectionsURL := fmt.Sprintf("%s/library/sections?X-Plex-Token=%s", base, url.QueryEscape(token))
				sectionsRes, err := Get(ctx, sectionsURL, resolveIP, map[string]string{"accept": "application/json"})
				if err != nil {
					return 0, err
				}
				if !sectionsRes.OK {
					return 0, nil
				}
				var sections struct {
					MediaContainer struct {
						Directory []struct {
							Key  string `json:"key"`
							Type string `json:"type"`
						} `json:"Directory"`
					} `json:"MediaContainer"`
				}
				_ = sectionsRes.JSON(&sections)
				for _, section := range sections.MediaContainer.Directory {
					isShow := section.Type == "show"
					if section.Type != "movie" && section.Type != "show" {
						continue
					}
					query := "unwatched=0"
					if isShow {
						query = "type=4&unwatched=0"
					}
					itemsURL := fmt.Sprintf("%s/library/sections/%s/all?%s&X-Plex-Token=%s", base, url.PathEscape(section.Key), query, url.QueryEscape(token))
					itemsRes, err := Get(ctx, itemsURL, resolveIP, map[string]string{"accept": "application/json"})
					if err != nil {
						return count, err
					}
					if !itemsRes.OK {
						continue
					}
					var data struct {
						MediaContainer struct {
							Metadata []struct {
								RatingKey       string  `json:"ratingKey"`
								GUID            *string `json:"guid"`
								GrandparentGUID *string `json:"grandparentGuid"`
								GuidList        []struct {
									ID string `json:"id"`
								} `json:"Guid"`
								GrandparentTitle string `json:"grandparentTitle"`
								ParentIndex      *int   `json:"parentIndex"`
								Index            *int   `json:"index"`
								Duration         *int64 `json:"duration"`
								LastViewedAt     *int64 `json:"lastViewedAt"`
								ViewedAt         *int64 `json:"viewedAt"`
							} `json:"Metadata"`
						} `json:"MediaContainer"`
					}
					_ = itemsRes.JSON(&data)
					for _, item := range data.MediaContainer.Metadata {
						var guid *string
						if isShow {
							guid = item.GrandparentGUID
						} else {
							guid = item.GUID
						}
						if guid == nil || *guid == "" {
							for _, entry := range item.GuidList {
								if strings.Contains(entry.ID, "themoviedb") || strings.Contains(entry.ID, "tmdb") {
									value := entry.ID
									guid = &value
									break
								}
							}
						}
						tmdb := 0
						if guid != nil {
							re := regexp.MustCompile(`(\d+)`)
							if match := re.FindStringSubmatch(*guid); len(match) > 1 {
								tmdb, _ = strconv.Atoi(match[1])
							}
						}
						if tmdb == 0 {
							continue
						}
						libraryID := s.libraryForIDs(ctx, tmdb, 0)
						if libraryID == nil {
							continue
						}
						var episodeID any
						if isShow && item.ParentIndex != nil && item.Index != nil {
							episodeID = s.episodeID(ctx, *libraryID, *item.ParentIndex, *item.Index)
						}
						seconds := s.now() / 1000
						if item.LastViewedAt != nil {
							seconds = *item.LastViewedAt
						} else if item.ViewedAt != nil {
							seconds = *item.ViewedAt
						}
						watchedAt := seconds * 1000
						var duration any
						if item.Duration != nil {
							duration = *item.Duration
						}
						if _, err := s.db.Exec(ctx,
							`INSERT INTO watch_history (id, connection_id, provider_user, item_id, episode_id, provider_item_id, watched_at, completed, duration_ms, state, last_seen_at)
							 VALUES (?, ?, NULL, ?, ?, ?, ?, 1, ?, 'completed', ?)
							 ON CONFLICT(connection_id, provider_item_id) DO UPDATE SET watched_at = watch_history.watched_at, item_id = excluded.item_id, episode_id = excluded.episode_id,
							   duration_ms = COALESCE(excluded.duration_ms, watch_history.duration_ms), state = 'completed', last_seen_at = excluded.last_seen_at`,
							ids.NewULID(), conn.ID, *libraryID, episodeID, section.Key+":"+item.RatingKey, watchedAt, duration, watchedAt); err != nil {
							return count, err
						}
						count++
					}
				}
			}
			if _, err := s.db.Exec(ctx, `UPDATE media_server_connections SET last_sync_at = ? WHERE id = ?`, s.now(), conn.ID); err != nil {
				return count, err
			}
			return count, nil
		}()
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("watch history sync failed", "err", err, "connection", conn.ID)
			}
			continue
		}
		recorded += count
	}
	return recorded, nil
}

// SyncPlaybackSessions mirrors syncPlaybackSessions for active sessions.
func (s *Service) SyncPlaybackSessions(ctx context.Context) (int, error) {
	connections, err := s.connectionList(ctx, "")
	if err != nil {
		return 0, err
	}
	recorded := 0
	for _, conn := range connections {
		token := s.decryptToken(conn.TokenEnc)
		base := trimBase(conn.URL)
		resolveIP := ""
		if conn.ResolveIP != nil {
			resolveIP = *conn.ResolveIP
		}
		var userMapJSON sql.NullString
		_ = s.db.QueryRow(ctx, `SELECT user_map_json FROM media_server_connections WHERE id = ?`, conn.ID).Scan(&userMapJSON)
		userMap := s.parseUserMap(userMapJSON)
		now := s.now()
		count, err := func() (int, error) {
			count := 0
			if conn.Provider == "emby" || conn.Provider == "jellyfin" {
				headers := map[string]string{"x-emby-token": token}
				sessionsURL := fmt.Sprintf("%s/Sessions?api_key=%s", base, url.QueryEscape(token))
				res, err := Get(ctx, sessionsURL, resolveIP, headers)
				if err != nil {
					return 0, err
				}
				if !res.OK {
					return 0, nil
				}
				var sessions []struct {
					UserID     string `json:"UserId"`
					UserName   string `json:"UserName"`
					DeviceName string `json:"DeviceName"`
					Client     string `json:"Client"`
					AppVersion string `json:"ApplicationVersion"`
					Remote     string `json:"RemoteEndPoint"`
					PlayState  *struct {
						PositionTicks *int64 `json:"PositionTicks"`
						IsPaused      bool   `json:"IsPaused"`
						PlayMethod    string `json:"PlayMethod"`
						AudioIndex    *int   `json:"AudioStreamIndex"`
						SubtitleIndex *int   `json:"SubtitleStreamIndex"`
					} `json:"PlayState"`
					TranscodingInfo map[string]any `json:"TranscodingInfo"`
					NowPlayingItem  *struct {
						ID                string            `json:"Id"`
						Type              string            `json:"Type"`
						SeriesID          string            `json:"SeriesId"`
						IndexNumber       *int              `json:"IndexNumber"`
						ParentIndexNumber *int              `json:"ParentIndexNumber"`
						RunTimeTicks      *int64            `json:"RunTimeTicks"`
						ProviderIDs       map[string]string `json:"ProviderIds"`
						Container         string            `json:"Container"`
						Bitrate           *int64            `json:"Bitrate"`
						MediaStreams      []map[string]any  `json:"MediaStreams"`
					} `json:"NowPlayingItem"`
				}
				_ = res.JSON(&sessions)
				seriesCache := map[string]map[string]string{}
				for _, session := range sessions {
					item := session.NowPlayingItem
					if item == nil || item.ID == "" {
						continue
					}
					providerIDs := item.ProviderIDs
					if item.Type == "Episode" && item.SeriesID != "" {
						cacheKey := session.UserID + ":" + item.SeriesID
						if cached, ok := seriesCache[cacheKey]; ok {
							providerIDs = cached
						} else {
							path := "/Items/" + url.PathEscape(item.SeriesID)
							if session.UserID != "" {
								path = "/Users/" + url.PathEscape(session.UserID) + "/Items/" + url.PathEscape(item.SeriesID)
							}
							seriesURL := fmt.Sprintf("%s%s?Fields=ProviderIds&api_key=%s", base, path, url.QueryEscape(token))
							idsMap := map[string]string{}
							if seriesRes, err := Get(ctx, seriesURL, resolveIP, headers); err == nil && seriesRes.OK {
								var seriesData struct {
									ProviderIDs map[string]string `json:"ProviderIds"`
								}
								_ = seriesRes.JSON(&seriesData)
								idsMap = seriesData.ProviderIDs
							}
							seriesCache[cacheKey] = idsMap
							providerIDs = idsMap
						}
					}
					lower := providerIDsLower(providerIDs)
					tmdb := parseProviderID(lower, "tmdb", "tmdbid")
					tvdb := parseProviderID(lower, "tvdb", "tvdbid")
					if tmdb == 0 && tvdb == 0 {
						continue
					}
					libraryID := s.libraryForIDs(ctx, tmdb, tvdb)
					if libraryID == nil {
						continue
					}
					var episodeID any
					if item.Type == "Episode" && item.IndexNumber != nil && item.ParentIndexNumber != nil {
						episodeID = s.episodeID(ctx, *libraryID, *item.ParentIndexNumber, *item.IndexNumber)
					}
					providerUser := session.UserName
					if providerUser == "" {
						providerUser = session.UserID
					}
					if providerUser == "" {
						providerUser = "Unknown"
					}
					mappedUser := nullableUserID(userMap, providerUser, session.UserID)
					var positionTicks int64
					if session.PlayState != nil && session.PlayState.PositionTicks != nil {
						positionTicks = *session.PlayState.PositionTicks
					}
					positionMs := int64(math.Round(float64(positionTicks) / 10000))
					var durationMs int64
					if item.RunTimeTicks != nil {
						durationMs = int64(math.Round(float64(*item.RunTimeTicks) / 10000))
					}
					state := "playing"
					if session.PlayState != nil && session.PlayState.IsPaused {
						state = "paused"
					}
					var seasonNumber, episodeNumber any
					if item.Type == "Episode" {
						if item.ParentIndexNumber != nil {
							seasonNumber = *item.ParentIndexNumber
						}
						if item.IndexNumber != nil {
							episodeNumber = *item.IndexNumber
						}
					}
					sessionInfo := map[string]any{
						"device": session.DeviceName, "client": session.Client, "appVersion": session.AppVersion,
						"remote": session.Remote, "bitrate": item.Bitrate, "container": item.Container,
						"audio": item.MediaStreams, "subtitles": item.MediaStreams, "video": nil, "transcode": session.TranscodingInfo,
					}
					sessionJSON, _ := json.Marshal(sessionInfo)
					providerItemID := "session:" + providerUser + ":" + item.ID
					if _, err := s.db.Exec(ctx,
						`INSERT INTO watch_history (id, connection_id, provider_user, user_id, item_id, episode_id, provider_item_id, watched_at, completed, position_ms, duration_ms, season_number, episode_number, session_json, state, last_seen_at)
						 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)
						 ON CONFLICT(connection_id, provider_item_id) DO UPDATE SET provider_user = excluded.provider_user,
						   user_id = COALESCE(excluded.user_id, watch_history.user_id), item_id = excluded.item_id, episode_id = excluded.episode_id,
						   position_ms = excluded.position_ms, duration_ms = excluded.duration_ms, season_number = excluded.season_number,
						   episode_number = excluded.episode_number, session_json = excluded.session_json, state = excluded.state, last_seen_at = excluded.last_seen_at`,
						ids.NewULID(), conn.ID, providerUser, mappedUser, *libraryID, episodeID, providerItemID, now, positionMs, durationMs, seasonNumber, episodeNumber, string(sessionJSON), state, now); err != nil {
						return 0, err
					}
					count++
				}
			} else if conn.Provider == "plex" {
				sessionsURL := fmt.Sprintf("%s/status/sessions?X-Plex-Token=%s", base, url.QueryEscape(token))
				res, err := Get(ctx, sessionsURL, resolveIP, map[string]string{"accept": "application/json"})
				if err != nil {
					return 0, err
				}
				if !res.OK {
					return 0, nil
				}
				var data struct {
					MediaContainer struct {
						Metadata []struct {
							RatingKey       string  `json:"ratingKey"`
							Type            string  `json:"type"`
							GrandparentGUID *string `json:"grandparentGuid"`
							GUID            *string `json:"guid"`
							GuidList        []struct {
								ID string `json:"id"`
							} `json:"Guid"`
							Index       *int   `json:"index"`
							ParentIndex *int   `json:"parentIndex"`
							ViewOffset  *int64 `json:"viewOffset"`
							Duration    *int64 `json:"duration"`
							User        *struct {
								ID    any    `json:"id"`
								Title string `json:"title"`
							} `json:"User"`
							Player *struct {
								State   string `json:"state"`
								Device  string `json:"device"`
								Product string `json:"product"`
							} `json:"Player"`
							Session *struct {
								Bandwidth *int64 `json:"bandwidth"`
							} `json:"Session"`
							Media []struct {
								Bitrate    *int64 `json:"bitrate"`
								Width      *int   `json:"width"`
								Height     *int   `json:"height"`
								Container  string `json:"container"`
								VideoCodec string `json:"videoCodec"`
								AudioCodec string `json:"audioCodec"`
							} `json:"Media"`
						} `json:"Metadata"`
					} `json:"MediaContainer"`
				}
				_ = res.JSON(&data)
				for _, item := range data.MediaContainer.Metadata {
					if item.RatingKey == "" {
						continue
					}
					candidates := []string{}
					if item.Type == "episode" && item.GrandparentGUID != nil {
						candidates = append(candidates, *item.GrandparentGUID)
					}
					if item.GUID != nil {
						candidates = append(candidates, *item.GUID)
					}
					for _, entry := range item.GuidList {
						candidates = append(candidates, entry.ID)
					}
					tmdb := 0
					for _, candidate := range candidates {
						if !regexp.MustCompile(`(?i)themoviedb|tmdb`).MatchString(candidate) {
							continue
						}
						if match := regexp.MustCompile(`(\d+)`).FindStringSubmatch(candidate); len(match) > 1 {
							tmdb, _ = strconv.Atoi(match[1])
							break
						}
					}
					if tmdb == 0 {
						continue
					}
					libraryID := s.libraryForIDs(ctx, tmdb, 0)
					if libraryID == nil {
						continue
					}
					var episodeID any
					if item.Type == "episode" && item.Index != nil && item.ParentIndex != nil {
						episodeID = s.episodeID(ctx, *libraryID, *item.ParentIndex, *item.Index)
					}
					providerUser := "Unknown"
					providerUserID := ""
					if item.User != nil {
						if item.User.Title != "" {
							providerUser = item.User.Title
						}
						if item.User.ID != nil {
							providerUserID = fmt.Sprint(item.User.ID)
							if providerUser == "Unknown" {
								providerUser = providerUserID
							}
						}
					}
					mappedUser := nullableUserID(userMap, providerUser, providerUserID)
					state := "playing"
					if item.Player != nil && item.Player.State == "paused" {
						state = "paused"
					}
					var seasonNumber, episodeNumber any
					if item.Type == "episode" {
						if item.ParentIndex != nil {
							seasonNumber = *item.ParentIndex
						}
						if item.Index != nil {
							episodeNumber = *item.Index
						}
					}
					var positionMs, durationMs int64
					if item.ViewOffset != nil {
						positionMs = *item.ViewOffset
					}
					if item.Duration != nil {
						durationMs = *item.Duration
					}
					sessionInfo := map[string]any{
						"device": "", "client": "", "appVersion": "", "remote": nil,
						"playMethod": "DirectPlay", "container": nil, "video": nil, "audio": []any{}, "subtitles": []any{},
					}
					if item.Player != nil {
						sessionInfo["device"] = item.Player.Device
						sessionInfo["client"] = item.Player.Product
					}
					if len(item.Media) > 0 {
						media := item.Media[0]
						sessionInfo["container"] = media.Container
						sessionInfo["bitrate"] = media.Bitrate
						sessionInfo["video"] = map[string]any{"codec": media.VideoCodec, "width": media.Width, "height": media.Height, "bitrate": media.Bitrate}
					}
					sessionJSON, _ := json.Marshal(sessionInfo)
					providerItemID := "session:" + providerUser + ":" + item.RatingKey
					if _, err := s.db.Exec(ctx,
						`INSERT INTO watch_history (id, connection_id, provider_user, user_id, item_id, episode_id, provider_item_id, watched_at, completed, position_ms, duration_ms, season_number, episode_number, session_json, state, last_seen_at)
						 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)
						 ON CONFLICT(connection_id, provider_item_id) DO UPDATE SET provider_user = excluded.provider_user,
						   user_id = COALESCE(excluded.user_id, watch_history.user_id), item_id = excluded.item_id, episode_id = excluded.episode_id,
						   position_ms = excluded.position_ms, duration_ms = excluded.duration_ms, season_number = excluded.season_number,
						   episode_number = excluded.episode_number, session_json = excluded.session_json, state = excluded.state, last_seen_at = excluded.last_seen_at`,
						ids.NewULID(), conn.ID, providerUser, mappedUser, *libraryID, episodeID, providerItemID, now, positionMs, durationMs, seasonNumber, episodeNumber, string(sessionJSON), state, now); err != nil {
						return 0, err
					}
					count++
				}
			}
			if _, err := s.db.Exec(ctx,
				`UPDATE watch_history SET state = 'stopped' WHERE connection_id = ? AND completed = 0 AND state IN ('playing','paused') AND COALESCE(last_seen_at, 0) < ?`,
				conn.ID, now-10*60_000); err != nil {
				return count, err
			}
			return count, nil
		}()
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("playback session sync failed", "err", err, "connection", conn.ID)
			}
			continue
		}
		recorded += count
	}
	return recorded, nil
}

var _ = errors.Is
