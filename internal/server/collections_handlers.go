package server

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
)

func decodeCollectionRules(body map[string]any) (*catalog.CollectionRules, error) {
	raw, ok := body["rules"]
	if !ok || raw == nil {
		return nil, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, validationError("rules", "Invalid input: expected object")
	}
	rules := &catalog.CollectionRules{}
	if value, ok := obj["kinds"]; ok && value != nil {
		list, ok := value.([]any)
		if !ok {
			return nil, validationError("rules.kinds", "Invalid input: expected array")
		}
		for _, entry := range list {
			str, ok := entry.(string)
			if !ok || !validKinds[str] {
				return nil, validationError("rules.kinds", `Invalid option: expected one of ["movie","series","anime"]`)
			}
			rules.Kinds = append(rules.Kinds, str)
		}
	}
	for _, field := range []string{"tags", "genres", "studios"} {
		if value, ok := obj[field]; ok && value != nil {
			list, ok := value.([]any)
			if !ok {
				return nil, validationError("rules."+field, "Invalid input: expected array")
			}
			var out []string
			for _, entry := range list {
				str, ok := entry.(string)
				if !ok {
					return nil, validationError("rules."+field, "Invalid input: expected string")
				}
				out = append(out, str)
			}
			switch field {
			case "tags":
				rules.Tags = out
			case "genres":
				rules.Genres = out
			case "studios":
				rules.Studios = out
			}
		}
	}
	if parsed, err := nullableIntField(obj, "yearFrom", -1<<30, 1<<30); err != nil {
		return nil, err
	} else if parsed != nil {
		rules.YearFrom = parsed
	}
	if parsed, err := nullableIntField(obj, "yearTo", -1<<30, 1<<30); err != nil {
		return nil, err
	} else if parsed != nil {
		rules.YearTo = parsed
	}
	if value, err := nullableFloatField(obj, "minRating"); err != nil {
		return nil, err
	} else if value != nil {
		rules.MinRating = value
	}
	if value, err := optionalBool(obj, "monitored"); err != nil {
		return nil, err
	} else if value != nil {
		rules.Monitored = value
	}
	return rules, nil
}

func (s *Server) handleListCollections(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	collections, err := s.catalogService().ListCollections(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, collections)
	return nil
}

func (s *Server) handleSaveCollection(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	description, err := nullableStringField(body, "description")
	if err != nil {
		return err
	}
	rules, err := decodeCollectionRules(body)
	if err != nil {
		return err
	}
	idValue, err := nullableStringField(body, "id")
	if err != nil {
		return err
	}
	collection, err := s.catalogService().SaveCollection(r.Context(), catalog.SaveCollectionInput{
		ID: idValue, Name: name, Description: description, Rules: rules,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, collection)
	return nil
}

func (s *Server) handleDeleteCollection(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if err := s.catalogService().RemoveCollection(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleGetCollection(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	collection, items, err := s.catalogService().GetCollection(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"collection": collection, "items": items})
	return nil
}

func (s *Server) handleAddCollectionItems(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	raw, ok := body["itemIds"]
	if !ok {
		return validationError("itemIds", "Invalid input: expected array, received undefined")
	}
	list, ok := raw.([]any)
	if !ok {
		return validationError("itemIds", "Invalid input: expected array")
	}
	if len(list) < 1 {
		return validationError("itemIds", "Too small: expected array to have >=1 items")
	}
	if len(list) > 10000 {
		return validationError("itemIds", "Too big: expected array to have <=10000 items")
	}
	var itemIDs []string
	for _, entry := range list {
		str, ok := entry.(string)
		if !ok {
			return validationError("itemIds", "Invalid input: expected string")
		}
		itemIDs = append(itemIDs, str)
	}
	added, err := s.catalogService().AddCollectionItems(r.Context(), r.PathValue("id"), itemIDs)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added})
	return nil
}

func (s *Server) handleRemoveCollectionItem(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if err := s.catalogService().RemoveCollectionItem(r.Context(), r.PathValue("id"), r.PathValue("itemId")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	query := r.URL.Query()
	parseOptionalMs := func(name string) (*int64, error) {
		raw := query.Get(name)
		if raw == "" {
			return nil, nil
		}
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			// zod coerce accepts float strings too.
			f, ferr := strconv.ParseFloat(raw, 64)
			if ferr != nil {
				return nil, validationError(name, "Invalid input: expected number")
			}
			value = int64(f)
		}
		return &value, nil
	}
	fromPtr, err := parseOptionalMs("from")
	if err != nil {
		return err
	}
	toPtr, err := parseOptionalMs("to")
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	from := now - 7*86_400_000
	if fromPtr != nil {
		from = *fromPtr
	}
	to := now + 30*86_400_000
	if toPtr != nil {
		to = *toPtr
	}
	monitoredParam := query.Get("monitored")
	if monitoredParam != "" && monitoredParam != "true" && monitoredParam != "false" {
		return validationError("monitored", `Invalid option: expected one of ["true","false"]`)
	}
	allowedKinds := []string{}
	for _, descriptor := range s.modules.LibraryKindsForModules() {
		allowedKinds = append(allowedKinds, descriptor.ID)
	}
	var kinds []string
	if raw := query.Get("kinds"); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			for _, allowed := range allowedKinds {
				if part == allowed {
					kinds = append(kinds, part)
				}
			}
		}
	} else {
		kinds = allowedKinds
	}
	if len(kinds) == 0 {
		writeJSON(w, http.StatusOK, []any{})
		return nil
	}
	events, err := s.catalogService().Calendar(r.Context(), from, to, kinds, monitoredParam == "true")
	if err != nil {
		return err
	}
	if events == nil {
		events = []catalog.CalendarEvent{}
	}
	writeJSON(w, http.StatusOK, events)
	return nil
}

var _ = apierr.BadRequest
var _ = auth.RoleReadonly
