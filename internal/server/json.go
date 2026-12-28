package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/faaaaq/whydah/internal/apierr"
)

const maxBodyBytes = 64 * 1024 * 1024

// decodeObject reads a JSON or form-encoded request body into a string-keyed
// object, matching the body shapes accepted by the Node Fastify app.
func decodeObject(r *http.Request) (map[string]any, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return nil, apierr.New("request_error", "Unable to read request body", http.StatusBadRequest, nil)
	}
	if len(body) > maxBodyBytes {
		return nil, apierr.New("request_error", "Request body too large", http.StatusRequestEntityTooLarge, nil)
	}
	if len(body) == 0 {
		return map[string]any{}, nil
	}
	contentType := r.Header.Get("Content-Type")
	mediaType, _, parseErr := mime.ParseMediaType(contentType)
	if parseErr != nil {
		mediaType = strings.TrimSpace(strings.Split(contentType, ";")[0])
	}
	if mediaType == "application/x-www-form-urlencoded" {
		values, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, apierr.New("request_error", err.Error(), http.StatusBadRequest, nil)
		}
		out := map[string]any{}
		for key, list := range values {
			if len(list) == 1 {
				out[key] = list[0]
			} else {
				arr := make([]any, len(list))
				for i, item := range list {
					arr[i] = item
				}
				out[key] = arr
			}
		}
		return out, nil
	}
	if mediaType != "" && mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json") {
		return nil, apierr.New("request_error", "Unsupported Media Type: "+contentType, http.StatusUnsupportedMediaType, nil)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, apierr.New("request_error", err.Error(), http.StatusBadRequest, nil)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, validationError("", "Invalid input: expected object")
	}
	return object, nil
}

func validationError(field, message string) error {
	return apierr.Validation([]map[string]string{{"path": field, "message": message}})
}

func jsLen(value string) int { return len(utf16.Encode([]rune(value))) }

func requireString(body map[string]any, field string, minLen, maxLen int) (string, error) {
	value, ok := body[field]
	if !ok {
		return "", validationError(field, "Invalid input: expected string, received undefined")
	}
	str, ok := value.(string)
	if !ok {
		return "", validationError(field, fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(value)))
	}
	length := jsLen(str)
	if minLen > 0 && length < minLen {
		return "", validationError(field, fmt.Sprintf("Too small: expected string to have >=%d characters", minLen))
	}
	if maxLen > 0 && length > maxLen {
		return "", validationError(field, fmt.Sprintf("Too big: expected string to have <=%d characters", maxLen))
	}
	return str, nil
}

func optionalString(body map[string]any, field string) (*string, error) {
	value, ok := body[field]
	if !ok {
		return nil, nil
	}
	str, ok := value.(string)
	if !ok {
		return nil, validationError(field, fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(value)))
	}
	return &str, nil
}

func optionalBool(body map[string]any, field string) (*bool, error) {
	value, ok := body[field]
	if !ok {
		return nil, nil
	}
	b, ok := value.(bool)
	if !ok {
		return nil, validationError(field, fmt.Sprintf("Invalid input: expected boolean, received %s", jsonTypeName(value)))
	}
	return &b, nil
}

func optionalInt(body map[string]any, field string, minValue, maxValue int) (*int, error) {
	value, ok := body[field]
	if !ok {
		return nil, nil
	}
	var number float64
	switch v := value.(type) {
	case json.Number:
		parsed, err := strconv.ParseFloat(v.String(), 64)
		if err != nil {
			return nil, validationError(field, "Invalid input: expected number")
		}
		number = parsed
	case int:
		number = float64(v)
	case float64:
		number = v
	default:
		return nil, validationError(field, fmt.Sprintf("Invalid input: expected number, received %s", jsonTypeName(value)))
	}
	if number != float64(int(number)) {
		return nil, validationError(field, "Invalid input: expected integer")
	}
	parsed := int(number)
	if parsed < minValue {
		return nil, validationError(field, fmt.Sprintf("Too small: expected number to be >=%d", minValue))
	}
	if parsed > maxValue {
		return nil, validationError(field, fmt.Sprintf("Too big: expected number to be <=%d", maxValue))
	}
	return &parsed, nil
}

func optionalEnum(body map[string]any, field string, allowed []string) (*string, error) {
	value, ok := body[field]
	if !ok {
		return nil, nil
	}
	str, ok := value.(string)
	if !ok {
		return nil, validationError(field, fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(value)))
	}
	for _, candidate := range allowed {
		if str == candidate {
			return &str, nil
		}
	}
	return nil, validationError(field, fmt.Sprintf("Invalid option: expected one of %q", allowed))
}

func jsonTypeName(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number, float64, int, int64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return "unknown"
	}
}
