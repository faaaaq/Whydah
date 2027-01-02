package server

import (
	"encoding/base64"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/downloads"
)

type downloadWithClient struct {
	*downloads.Download
	ClientID   string `json:"clientId"`
	ClientName string `json:"clientName"`
}

func decodeBase64Lenient(value string) []byte {
	filtered := strings.Map(func(r rune) rune {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '/' || r == '=' {
			return r
		}
		return -1
	}, value)
	if decoded, err := base64.StdEncoding.DecodeString(filtered); err == nil {
		return decoded
	}
	decoded, _ := base64.RawStdEncoding.DecodeString(strings.TrimRight(filtered, "="))
	return decoded
}

func (s *Server) handleListDownloads(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	clientID := r.URL.Query().Get("clientId")
	kind, err := queryEnum(r, "kind", []string{"torrent", "usenet"}, "", false)
	if err != nil {
		return err
	}
	results := []any{}
	if s.downloadSvc == nil {
		writeJSON(w, http.StatusOK, results)
		return nil
	}
	for _, adapter := range s.downloadSvc.List() {
		if clientID != "" && adapter.ID() != clientID {
			continue
		}
		if kind != "" && adapter.Kind() != kind {
			continue
		}
		items, err := adapter.List(r.Context())
		if err != nil {
			results = append(results, map[string]any{
				"clientId": adapter.ID(), "clientName": adapter.Label(), "error": err.Error(),
			})
			continue
		}
		for i := range items {
			item := items[i]
			results = append(results, downloadWithClient{Download: &item, ClientID: adapter.ID(), ClientName: adapter.Label()})
		}
	}
	writeJSON(w, http.StatusOK, results)
	return nil
}

func (s *Server) handleGetDownload(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	clientID := r.PathValue("clientId")
	id := r.PathValue("id")
	if s.downloadSvc == nil {
		missingClientResponse(w)
		return nil
	}
	adapter, ok := s.downloadSvc.TryGet(clientID)
	if !ok {
		missingClientResponse(w)
		return nil
	}
	download, err := adapter.Get(r.Context(), id)
	if err != nil {
		return err
	}
	var details any
	if provider, ok := adapter.(downloads.DetailsProvider); ok {
		value, err := provider.Details(r.Context(), id)
		if err != nil {
			return err
		}
		details = value
	}
	writeJSON(w, http.StatusOK, map[string]any{"download": download, "details": details})
	return nil
}

func (s *Server) handleAddDownload(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	clientID, err := requireString(body, "clientId", 0, 0)
	if err != nil {
		return err
	}
	magnet, err := optionalString(body, "magnet")
	if err != nil {
		return err
	}
	urlValue, err := optionalString(body, "url")
	if err != nil {
		return err
	}
	torrentBase64, err := optionalString(body, "torrentBase64")
	if err != nil {
		return err
	}
	title, err := optionalString(body, "title")
	if err != nil {
		return err
	}
	category, err := optionalString(body, "category")
	if err != nil {
		return err
	}
	paused, err := optionalBool(body, "paused")
	if err != nil {
		return err
	}
	sequential, err := optionalBool(body, "sequential")
	if err != nil {
		return err
	}
	if s.downloadSvc == nil {
		missingClientResponse(w)
		return nil
	}
	adapter, ok := s.downloadSvc.TryGet(clientID)
	if !ok {
		missingClientResponse(w)
		return nil
	}
	var source downloads.AddSource
	switch {
	case downloadStringTruthy(magnet):
		source = downloads.AddSource{Type: "magnet", Value: *magnet}
	case downloadStringTruthy(torrentBase64):
		source = downloads.AddSource{Type: "file", Bytes: decodeBase64Lenient(*torrentBase64)}
	case downloadStringTruthy(urlValue):
		source = downloads.AddSource{Type: "url", Value: *urlValue}
	default:
		writeJSON(w, http.StatusOK, map[string]any{"error": "Provide a magnet, torrent file or URL"})
		return nil
	}
	result, err := adapter.Add(r.Context(), downloads.AddRequest{
		Kind: adapter.Kind(), Source: source, Title: title, Category: category,
		Paused: paused != nil && *paused, Sequential: sequential != nil && *sequential,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleDownloadAction(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	clientID := r.PathValue("clientId")
	id := r.PathValue("id")
	action := r.PathValue("action")
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	deleteFiles, err := optionalBool(body, "deleteFiles")
	if err != nil {
		return err
	}
	priority, err := optionalEnum(body, "priority", []string{"low", "normal", "high"})
	if err != nil {
		return err
	}
	sequential, err := optionalBool(body, "sequential")
	if err != nil {
		return err
	}
	position, err := optionalEnum(body, "position", []string{"top", "up", "down", "bottom"})
	if err != nil {
		return err
	}
	if s.downloadSvc == nil {
		missingClientResponse(w)
		return nil
	}
	adapter, ok := s.downloadSvc.TryGet(clientID)
	if !ok {
		missingClientResponse(w)
		return nil
	}
	ids := []string{id}
	switch action {
	case "pause":
		if err := adapter.Pause(r.Context(), ids); err != nil {
			return err
		}
	case "resume":
		if err := adapter.Resume(r.Context(), ids); err != nil {
			return err
		}
	case "recheck":
		if rechecker, ok := adapter.(downloads.Rechecker); ok {
			if err := rechecker.Recheck(r.Context(), ids); err != nil {
				return err
			}
		}
	case "reannounce":
		if reannouncer, ok := adapter.(downloads.Reannouncer); ok {
			if err := reannouncer.Reannounce(r.Context(), ids); err != nil {
				return err
			}
		}
	case "remove":
		df := false
		if deleteFiles != nil {
			df = *deleteFiles
		}
		if err := adapter.Remove(r.Context(), id, df); err != nil {
			return err
		}
	case "priority":
		if prioritizer, ok := adapter.(downloads.Prioritizer); ok {
			value := "normal"
			if priority != nil {
				value = *priority
			}
			if err := prioritizer.SetPriority(r.Context(), ids, value); err != nil {
				return err
			}
		}
	case "sequential":
		if setter, ok := adapter.(downloads.SequentialSetter); ok {
			value := true
			if sequential != nil {
				value = *sequential
			}
			if err := setter.SetSequential(r.Context(), id, value); err != nil {
				return err
			}
		}
	case "queue":
		if mover, ok := adapter.(downloads.QueueMover); ok {
			value := "top"
			if position != nil {
				value = *position
			}
			if err := mover.MoveQueue(r.Context(), id, value); err != nil {
				return err
			}
		}
	default:
		writeJSON(w, http.StatusOK, map[string]any{"error": "Unknown action " + action})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func parseIDList(body map[string]any, field string) ([]string, error) {
	raw, ok := body[field]
	if !ok {
		return nil, validationError(field, "Invalid input: expected array, received undefined")
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError(field, "Invalid input: expected array, received "+jsonTypeName(raw))
	}
	if len(list) < 1 {
		return nil, validationError(field, "Too small: expected array to have >=1 items")
	}
	out := make([]string, 0, len(list))
	for i, entry := range list {
		str, ok := entry.(string)
		if !ok {
			return nil, validationError(fmt.Sprintf("%s.%d", field, i), "Invalid input: expected string, received "+jsonTypeName(entry))
		}
		out = append(out, str)
	}
	return out, nil
}

func (s *Server) handleBulkDownloadAction(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	clientID := r.PathValue("clientId")
	action := r.PathValue("action")
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	ids, err := parseIDList(body, "ids")
	if err != nil {
		return err
	}
	deleteFiles, err := optionalBool(body, "deleteFiles")
	if err != nil {
		return err
	}
	if s.downloadSvc == nil {
		missingClientResponse(w)
		return nil
	}
	adapter, ok := s.downloadSvc.TryGet(clientID)
	if !ok {
		missingClientResponse(w)
		return nil
	}
	switch action {
	case "pause":
		if err := adapter.Pause(r.Context(), ids); err != nil {
			return err
		}
	case "resume":
		if err := adapter.Resume(r.Context(), ids); err != nil {
			return err
		}
	case "remove":
		df := false
		if deleteFiles != nil {
			df = *deleteFiles
		}
		for _, id := range ids {
			if err := adapter.Remove(r.Context(), id, df); err != nil {
				return err
			}
		}
	default:
		writeJSON(w, http.StatusOK, map[string]any{"error": "Unknown action " + action})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleDownloadStats(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	clientID := r.PathValue("clientId")
	if s.downloadSvc == nil {
		missingClientResponse(w)
		return nil
	}
	adapter, ok := s.downloadSvc.TryGet(clientID)
	if !ok {
		missingClientResponse(w)
		return nil
	}
	stats, err := adapter.Stats(r.Context())
	if err != nil {
		return err
	}
	limits, err := adapter.Limits(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"stats": stats, "limits": limits})
	return nil
}

func (s *Server) handleDownloadLimits(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	clientID := r.PathValue("clientId")
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	limits := &downloads.Limits{}
	if limits.DownloadLimit, err = optionalNumberBound(body, "downloadLimit", 0, 0, false); err != nil {
		return err
	}
	if limits.UploadLimit, err = optionalNumberBound(body, "uploadLimit", 0, 0, false); err != nil {
		return err
	}
	if limits.AltSpeedEnabled, err = optionalBool(body, "altSpeedEnabled"); err != nil {
		return err
	}
	if limits.QueueingEnabled, err = optionalBool(body, "queueingEnabled"); err != nil {
		return err
	}
	if limits.MaxActiveDownloads, err = optionalNumberBound(body, "maxActiveDownloads", 1, 1000, true); err != nil {
		return err
	}
	if limits.MaxActiveUploads, err = optionalNumberBound(body, "maxActiveUploads", 1, 1000, true); err != nil {
		return err
	}
	if limits.MaxActiveTorrents, err = optionalNumberBound(body, "maxActiveTorrents", 1, 2000, true); err != nil {
		return err
	}
	if limits.MaxActiveCheckingTorrents, err = optionalNumberBound(body, "maxActiveCheckingTorrents", 1, 100, true); err != nil {
		return err
	}
	if limits.DontCountSlowTorrents, err = optionalBool(body, "dontCountSlowTorrents"); err != nil {
		return err
	}
	if limits.SlowTorrentDlRateThreshold, err = optionalNumberBound(body, "slowTorrentDlRateThreshold", 0, 1_000_000, false); err != nil {
		return err
	}
	if limits.SlowTorrentUpRateThreshold, err = optionalNumberBound(body, "slowTorrentUpRateThreshold", 0, 1_000_000, false); err != nil {
		return err
	}
	if limits.MaxConnections, err = optionalNumberBound(body, "maxConnections", 1, 100_000, true); err != nil {
		return err
	}
	if limits.MaxConnectionsPerTorrent, err = optionalNumberBound(body, "maxConnectionsPerTorrent", 1, 10_000, true); err != nil {
		return err
	}
	if limits.MaxUploads, err = optionalNumberBound(body, "maxUploads", 1, 10_000, true); err != nil {
		return err
	}
	if limits.MaxUploadsPerTorrent, err = optionalNumberBound(body, "maxUploadsPerTorrent", 1, 1_000, true); err != nil {
		return err
	}
	if limits.ListenPort, err = optionalNumberBound(body, "listenPort", 1, 65_535, true); err != nil {
		return err
	}
	if s.downloadSvc == nil {
		missingClientResponse(w)
		return nil
	}
	adapter, ok := s.downloadSvc.TryGet(clientID)
	if !ok {
		missingClientResponse(w)
		return nil
	}
	if err := adapter.SetLimits(r.Context(), limits); err != nil {
		return err
	}
	updated, err := adapter.Limits(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"limits": updated})
	return nil
}

func (s *Server) handleDownloadPauseAll(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if s.downloadSvc != nil {
		if adapter, ok := s.downloadSvc.TryGet(r.PathValue("clientId")); ok {
			if resumer, ok := adapter.(downloads.PauseAllResumer); ok {
				if err := resumer.PauseAll(r.Context()); err != nil {
					return err
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleDownloadResumeAll(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if s.downloadSvc != nil {
		if adapter, ok := s.downloadSvc.TryGet(r.PathValue("clientId")); ok {
			if resumer, ok := adapter.(downloads.PauseAllResumer); ok {
				if err := resumer.ResumeAll(r.Context()); err != nil {
					return err
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleDownloadServersList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	servers := []downloads.UsenetServerConfig{}
	if s.downloadSvc != nil {
		if adapter, ok := s.downloadSvc.TryGet(r.PathValue("clientId")); ok {
			if manager, ok := adapter.(downloads.ServerManager); ok {
				list, err := manager.Servers(r.Context())
				if err != nil {
					return err
				}
				if list != nil {
					servers = list
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, servers)
	return nil
}

func requiredNestedNumber(obj map[string]any, field, path string, min, max float64) (float64, error) {
	if _, ok := obj[field]; !ok {
		return 0, validationError(path, "Invalid input: expected number, received undefined")
	}
	value, err := optionalNumberBound(obj, field, min, max, false)
	if err != nil {
		return 0, prefixValidationPath(err, pathPrefix(path, field))
	}
	return *value, nil
}

func requiredNestedString(obj map[string]any, field, path string) (string, error) {
	value, ok := obj[field]
	if !ok {
		return "", validationError(path, "Invalid input: expected string, received undefined")
	}
	str, ok := value.(string)
	if !ok {
		return "", validationError(path, "Invalid input: expected string, received "+jsonTypeName(value))
	}
	return str, nil
}

func requiredNestedBool(obj map[string]any, field, path string) (bool, error) {
	value, ok := obj[field]
	if !ok {
		return false, validationError(path, "Invalid input: expected boolean, received undefined")
	}
	b, ok := value.(bool)
	if !ok {
		return false, validationError(path, "Invalid input: expected boolean, received "+jsonTypeName(value))
	}
	return b, nil
}

func pathPrefix(path, field string) string {
	if strings.HasSuffix(path, "."+field) {
		return strings.TrimSuffix(path, field)
	}
	if strings.HasSuffix(path, field) {
		return strings.TrimSuffix(path, field)
	}
	return ""
}

func optionalNestedString(obj map[string]any, field, path string) (*string, error) {
	value, ok := obj[field]
	if !ok {
		return nil, nil
	}
	str, ok := value.(string)
	if !ok {
		return nil, validationError(path, "Invalid input: expected string, received "+jsonTypeName(value))
	}
	return &str, nil
}

func (s *Server) handleDownloadServersSave(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if s.downloadSvc == nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Client does not support server management"})
		return nil
	}
	adapter, ok := s.downloadSvc.TryGet(r.PathValue("clientId"))
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Client does not support server management"})
		return nil
	}
	manager, ok := adapter.(downloads.ServerManager)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Client does not support server management"})
		return nil
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rawServers, ok := body["servers"]
	if !ok {
		return validationError("servers", "Invalid input: expected array, received undefined")
	}
	list, ok := rawServers.([]any)
	if !ok {
		return validationError("servers", "Invalid input: expected array, received "+jsonTypeName(rawServers))
	}
	servers := make([]downloads.UsenetServerConfig, 0, len(list))
	for i, entry := range list {
		prefix := fmt.Sprintf("servers.%d", i)
		obj, ok := entry.(map[string]any)
		if !ok {
			return validationError(prefix, "Invalid input: expected object, received "+jsonTypeName(entry))
		}
		name, err := requiredNestedString(obj, "name", prefix+".name")
		if err != nil {
			return err
		}
		host, err := requiredNestedString(obj, "host", prefix+".host")
		if err != nil {
			return err
		}
		port, err := requiredNestedNumber(obj, "port", prefix+".port", -math.MaxFloat64, 0)
		if err != nil {
			return err
		}
		username, err := optionalNestedString(obj, "username", prefix+".username")
		if err != nil {
			return err
		}
		password, err := optionalNestedString(obj, "password", prefix+".password")
		if err != nil {
			return err
		}
		ssl, err := requiredNestedBool(obj, "ssl", prefix+".ssl")
		if err != nil {
			return err
		}
		priority, err := requiredNestedNumber(obj, "priority", prefix+".priority", -math.MaxFloat64, 0)
		if err != nil {
			return err
		}
		connections, err := requiredNestedNumber(obj, "connections", prefix+".connections", -math.MaxFloat64, 0)
		if err != nil {
			return err
		}
		enabled, err := requiredNestedBool(obj, "enabled", prefix+".enabled")
		if err != nil {
			return err
		}
		passwordValue := ""
		if password != nil {
			passwordValue = *password
		}
		servers = append(servers, downloads.UsenetServerConfig{
			Name: name, Host: host, Port: port, Username: username, Password: passwordValue,
			SSL: ssl, Priority: priority, Connections: connections, Enabled: enabled,
		})
	}
	if err := manager.SetServers(r.Context(), servers); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleDownloadRefresh(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if s.acquisitionSvc == nil {
		writeJSON(w, http.StatusOK, map[string]any{"updated": 0, "completed": []string{}})
		return nil
	}
	result, err := s.acquisitionSvc.Refresh(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleSeedingPoliciesPublic(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	policies, err := s.catalogService().SeedingPolicies(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, policies)
	return nil
}
