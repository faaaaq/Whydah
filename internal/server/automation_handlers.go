package server

import (
	"encoding/json"
	"math"
	"net/http"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/automation"
	"github.com/faaaaq/whydah/internal/filters"
)

var filterOperatorOptions = []string{"is", "isNot", "contains", "notContains", "matches", "greaterThan", "lessThan", "in", "notIn"}

func parseFilterValue(raw any, path string) (any, error) {
	switch value := raw.(type) {
	case string:
		return value, nil
	case bool:
		return value, nil
	case json.Number:
		parsed, err := value.Float64()
		if err != nil || math.IsNaN(parsed) {
			return nil, validationError(path, "Invalid input: expected number")
		}
		return parsed, nil
	case float64:
		return value, nil
	case int:
		return float64(value), nil
	case int64:
		return float64(value), nil
	case []any:
		out := make([]any, 0, len(value))
		for i, item := range value {
			itemPath := path + "." + itoa(i)
			switch entry := item.(type) {
			case string:
				out = append(out, entry)
			case json.Number:
				parsed, err := entry.Float64()
				if err != nil || math.IsNaN(parsed) {
					return nil, validationError(itemPath, "Invalid input: expected number")
				}
				out = append(out, parsed)
			case float64:
				out = append(out, entry)
			case int:
				out = append(out, float64(entry))
			case int64:
				out = append(out, float64(entry))
			default:
				return nil, validationError(itemPath, "Invalid input: expected string or number, received "+jsonTypeName(item))
			}
		}
		return out, nil
	default:
		return nil, validationError(path, "Invalid input: expected string, number, boolean or array, received "+jsonTypeName(raw))
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

func parseFilterNode(raw any, path string, allowedFields []string) (filters.Node, error) {
	object, ok := raw.(map[string]any)
	if !ok {
		return filters.Node{}, validationError(path, "Invalid input: expected object, received "+jsonTypeName(raw))
	}
	typeValue, present := object["type"]
	if !present {
		return filters.Node{}, validationError(path+".type", `Invalid input: expected "condition" or "group", received undefined`)
	}
	nodeType, ok := typeValue.(string)
	if !ok {
		return filters.Node{}, validationError(path+".type", "Invalid input: expected string, received "+jsonTypeName(typeValue))
	}
	switch nodeType {
	case "condition":
		fieldValue, present := object["field"]
		if !present {
			return filters.Node{}, validationError(path+".field", "Invalid input: expected string, received undefined")
		}
		field, ok := fieldValue.(string)
		if !ok {
			return filters.Node{}, validationError(path+".field", "Invalid input: expected string, received "+jsonTypeName(fieldValue))
		}
		if allowedFields != nil {
			valid := false
			for _, candidate := range allowedFields {
				if field == candidate {
					valid = true
					break
				}
			}
			if !valid {
				return filters.Node{}, validationError(path+".field", "Invalid option: expected one of "+formatStringList(allowedFields))
			}
		}
		operatorValue, present := object["operator"]
		if !present {
			return filters.Node{}, validationError(path+".operator", "Invalid input: expected string, received undefined")
		}
		operator, ok := operatorValue.(string)
		if !ok {
			return filters.Node{}, validationError(path+".operator", "Invalid input: expected string, received "+jsonTypeName(operatorValue))
		}
		validOperator := false
		for _, candidate := range filterOperatorOptions {
			if operator == candidate {
				validOperator = true
				break
			}
		}
		if !validOperator {
			return filters.Node{}, validationError(path+".operator", "Invalid option: expected one of "+formatStringList(filterOperatorOptions))
		}
		valueRaw, present := object["value"]
		if !present {
			return filters.Node{}, validationError(path+".value", "Invalid input: expected value, received undefined")
		}
		value, err := parseFilterValue(valueRaw, path+".value")
		if err != nil {
			return filters.Node{}, err
		}
		return filters.Node{Type: "condition", Field: field, Operator: operator, Value: value}, nil
	case "group":
		logicValue, present := object["logic"]
		if !present {
			return filters.Node{}, validationError(path+".logic", "Invalid input: expected string, received undefined")
		}
		logic, ok := logicValue.(string)
		if !ok {
			return filters.Node{}, validationError(path+".logic", "Invalid input: expected string, received "+jsonTypeName(logicValue))
		}
		if logic != "and" && logic != "or" {
			return filters.Node{}, validationError(path+".logic", `Invalid option: expected one of ["and","or"]`)
		}
		childrenValue, present := object["children"]
		if !present {
			return filters.Node{}, validationError(path+".children", "Invalid input: expected array, received undefined")
		}
		childrenList, ok := childrenValue.([]any)
		if !ok {
			return filters.Node{}, validationError(path+".children", "Invalid input: expected array, received "+jsonTypeName(childrenValue))
		}
		children := make([]filters.Node, 0, len(childrenList))
		for i, entry := range childrenList {
			child, err := parseFilterNode(entry, path+".children."+itoa(i), allowedFields)
			if err != nil {
				return filters.Node{}, err
			}
			children = append(children, child)
		}
		node := filters.Node{Type: "group", Logic: logic, Children: children}
		if negateRaw, present := object["negate"]; present {
			negate, ok := negateRaw.(bool)
			if !ok {
				return filters.Node{}, validationError(path+".negate", "Invalid input: expected boolean, received "+jsonTypeName(negateRaw))
			}
			node.Negate = negate
		}
		return node, nil
	default:
		return filters.Node{}, validationError(path+".type", `Invalid input: expected "condition" or "group", received `+jsonTypeName(typeValue))
	}
}

func formatStringList(values []string) string {
	encoded, _ := json.Marshal(values)
	return string(encoded)
}

func (s *Server) handleAutomationCatalog(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"triggers": automation.TriggerCatalog, "actions": automation.ActionCatalog})
	return nil
}

func (s *Server) handleListAutomationRules(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	rules, err := s.automationSvc.List(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rules)
	return nil
}

func parseAutomationActions(body map[string]any) ([]automation.Action, error) {
	raw, present := body["actions"]
	if !present {
		return []automation.Action{}, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError("actions", "Invalid input: expected array, received "+jsonTypeName(raw))
	}
	out := make([]automation.Action, 0, len(list))
	for i, entry := range list {
		path := "actions." + itoa(i)
		object, ok := entry.(map[string]any)
		if !ok {
			return nil, validationError(path, "Invalid input: expected object, received "+jsonTypeName(entry))
		}
		typeRaw, present := object["type"]
		if !present {
			return nil, validationError(path+".type", "Invalid input: expected string, received undefined")
		}
		actionType, ok := typeRaw.(string)
		if !ok {
			return nil, validationError(path+".type", "Invalid input: expected string, received "+jsonTypeName(typeRaw))
		}
		params := map[string]any{}
		if paramsRaw, present := object["params"]; present {
			if paramsRaw == nil {
				return nil, validationError(path+".params", "Invalid input: expected record, received null")
			}
			paramsMap, ok := paramsRaw.(map[string]any)
			if !ok {
				return nil, validationError(path+".params", "Invalid input: expected record, received "+jsonTypeName(paramsRaw))
			}
			params = paramsMap
		}
		out = append(out, automation.Action{Type: actionType, Params: params})
	}
	return out, nil
}

func (s *Server) handleSaveAutomationRule(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	idValue, err := optionalString(body, "id")
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	triggerType, err := requireString(body, "triggerType", 0, 0)
	if err != nil {
		return err
	}
	var conditions *filters.Node
	if raw, present := body["conditions"]; present && raw != nil {
		node, err := parseFilterNode(raw, "conditions", nil)
		if err != nil {
			return err
		}
		conditions = &node
	}
	actions, err := parseAutomationActions(body)
	if err != nil {
		return err
	}
	enabled, err := optionalBoolDefault(body, "enabled", true)
	if err != nil {
		return err
	}
	dryRun, err := optionalBoolDefault(body, "dryRun", false)
	if err != nil {
		return err
	}
	id, err := s.automationSvc.Save(r.Context(), automation.SaveInput{
		ID: idValue, Name: name, TriggerType: triggerType, Conditions: conditions,
		Actions: actions, Enabled: &enabled, DryRun: dryRun,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Server) handleDeleteAutomationRule(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if err := s.automationSvc.Delete(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleTestAutomationRule(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	rules, err := s.automationSvc.List(r.Context())
	if err != nil {
		return err
	}
	var rule *automation.Rule
	for i := range rules {
		if rules[i].ID == r.PathValue("id") {
			rule = &rules[i]
			break
		}
	}
	if rule == nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Rule not found"})
		return nil
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	contextMap := map[string]any{}
	if raw, present := body["context"]; present {
		if raw == nil {
			return validationError("context", "Invalid input: expected record, received null")
		}
		contextObject, ok := raw.(map[string]any)
		if !ok {
			return validationError("context", "Invalid input: expected record, received "+jsonTypeName(raw))
		}
		contextMap = contextObject
	}
	contextMap["eventType"] = rule.TriggerType
	if rule.Conditions != nil && !filters.ConditionsMatch(*rule.Conditions, contextMap) {
		writeJSON(w, http.StatusOK, map[string]any{"matched": false, "executed": []string{}, "skipped": []string{}})
		return nil
	}
	dryRunRule := *rule
	dryRunRule.DryRun = true
	result, err := s.automationSvc.RunRule(r.Context(), dryRunRule, contextMap)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"matched": true, "executed": result.Executed, "skipped": result.Skipped})
	return nil
}

// --- notifications ---

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	list, err := s.notificationSvc.List(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func requiredRecordField(body map[string]any, field string) (map[string]any, error) {
	raw, present := body[field]
	if !present {
		return nil, validationError(field, "Invalid input: expected record, received undefined")
	}
	if raw == nil {
		return nil, validationError(field, "Invalid input: expected record, received null")
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, validationError(field, "Invalid input: expected record, received "+jsonTypeName(raw))
	}
	return object, nil
}

func (s *Server) handleSaveNotification(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	idValue, err := optionalString(body, "id")
	if err != nil {
		return err
	}
	kind, err := requiredBodyEnum(body, "kind", []string{"discord", "telegram", "pushover", "webhook", "email"})
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	settings, err := requiredRecordField(body, "settings")
	if err != nil {
		return err
	}
	enabled, err := optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	id, err := s.notificationSvc.Save(r.Context(), idValue, kind, name, settings, enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Server) handleDeleteNotification(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.notificationSvc.Delete(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleTestNotification(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	result := s.notificationSvc.Test(r.Context(), r.PathValue("id"))
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleListNotificationRules(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	rules, err := s.notificationSvc.Rules(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rules)
	return nil
}

func (s *Server) handleSaveNotificationRule(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	idValue, err := optionalString(body, "id")
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 0, 0)
	if err != nil {
		return err
	}
	triggerType, err := requireString(body, "triggerType", 0, 0)
	if err != nil {
		return err
	}
	raw, present := body["providerIds"]
	if !present {
		return validationError("providerIds", "Invalid input: expected array, received undefined")
	}
	list, ok := raw.([]any)
	if !ok {
		return validationError("providerIds", "Invalid input: expected array, received "+jsonTypeName(raw))
	}
	providerIDs := make([]string, 0, len(list))
	for i, entry := range list {
		str, ok := entry.(string)
		if !ok {
			return validationError("providerIds."+itoa(i), "Invalid input: expected string, received "+jsonTypeName(entry))
		}
		providerIDs = append(providerIDs, str)
	}
	enabled, err := optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	id, err := s.notificationSvc.SaveRule(r.Context(), idValue, name, triggerType, providerIDs, enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Server) handleDeleteNotificationRule(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.notificationSvc.DeleteRule(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListMyNotifications(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	list, err := s.notificationSvc.ListForUser(r.Context(), ctxAuth.UserID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (s *Server) handleSaveMyNotification(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	kind, err := optionalEnumDefault(body, "kind", []string{"discord"}, "discord")
	if err != nil {
		return err
	}
	name, err := optionalStringBounds(body, "name", 1, 0)
	if err != nil {
		return err
	}
	settings, err := requiredRecordField(body, "settings")
	if err != nil {
		return err
	}
	webhookRaw, present := settings["webhookUrl"]
	if !present {
		return validationError("settings.webhookUrl", "Invalid input: expected string, received undefined")
	}
	webhook, ok := webhookRaw.(string)
	if !ok {
		return validationError("settings.webhookUrl", "Invalid input: expected string, received "+jsonTypeName(webhookRaw))
	}
	if len(webhook) < 1 {
		return validationError("settings.webhookUrl", "Too small: expected string to have >=1 characters")
	}
	cleanedSettings := map[string]any{"webhookUrl": webhook}
	if rawDiscord, present := settings["discordUserId"]; present {
		discord, ok := rawDiscord.(string)
		if !ok {
			return validationError("settings.discordUserId", "Invalid input: expected string, received "+jsonTypeName(rawDiscord))
		}
		cleanedSettings["discordUserId"] = discord
	}
	enabled, err := optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	id, err := s.notificationSvc.SaveForUser(r.Context(), ctxAuth.UserID, kind, name, cleanedSettings, enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Server) handleDeleteMyNotification(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	if err := s.notificationSvc.DeleteForUser(r.Context(), ctxAuth.UserID, r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleTestMyNotification(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	result := s.notificationSvc.TestForUser(r.Context(), ctxAuth.UserID, r.PathValue("id"))
	writeJSON(w, http.StatusOK, result)
	return nil
}

// --- storage ---

func (s *Server) handleStorageOverview(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	overview, err := s.storageSvc.Overview(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, overview)
	return nil
}

func (s *Server) handleStoragePermissions(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	permissions, err := s.storageSvc.Permissions(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, permissions)
	return nil
}

func (s *Server) handleStorageForecast(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	forecast, err := s.storageSvc.Forecast(r.Context(), 30)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, forecast)
	return nil
}

func (s *Server) handleStorageDuplicates(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	duplicates, err := s.storageSvc.Duplicates(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, duplicates)
	return nil
}

func (s *Server) handleStorageCleanupPreview(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	preview, err := s.storageSvc.CleanupPreview(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, preview)
	return nil
}
