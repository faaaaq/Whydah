// Package apierr defines the Whydah API error shape shared by services and
// HTTP handlers. It mirrors packages/core/src/lib/errors.ts.
package apierr

import "net/http"

// Error is an application error that maps directly to an HTTP error response.
type Error struct {
	Code      string
	Message   string
	Status    int
	Details   any
	Transient bool `json:"-"`
}

func (e *Error) Error() string { return e.Message }

// New creates an Error with explicit fields.
func New(code, message string, status int, details any) *Error {
	return &Error{Code: code, Message: message, Status: status, Details: details}
}

// Transient returns a retryable 503 error.
func Transient(code, message string, details any) *Error {
	return &Error{Code: code, Message: message, Status: http.StatusServiceUnavailable, Details: details, Transient: true}
}

// BadRequest returns a 400 bad_request error.
func BadRequest(message string, details any) *Error {
	return New("bad_request", message, http.StatusBadRequest, details)
}

// Validation returns a 400 validation_error response.
func Validation(details any) *Error {
	return New("validation_error", "Invalid request", http.StatusBadRequest, details)
}

// NotFound returns a 404 not_found error.
func NotFound(what string) *Error {
	return New("not_found", what+" not found", http.StatusNotFound, nil)
}

// Unauthorized returns a 401 unauthorized error.
func Unauthorized(message string) *Error {
	if message == "" {
		message = "Authentication required"
	}
	return New("unauthorized", message, http.StatusUnauthorized, nil)
}

// Forbidden returns a 403 forbidden error.
func Forbidden(message string) *Error {
	if message == "" {
		message = "Insufficient permissions"
	}
	return New("forbidden", message, http.StatusForbidden, nil)
}
