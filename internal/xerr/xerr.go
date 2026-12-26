package xerr

import (
	"errors"
	"net/http"
)

// Result bundles a response payload with mutated object updates, deletes, and effects.
type Result[T any] struct {
	Payload T
	Updates []any
	Deletes []any
	Effects []any
}

// StatusError carries an HTTP status code and machine-readable error code.
type StatusError struct {
	StatusCode int
	Code       string
	Message    string
	Err        error
}

func (e *StatusError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return http.StatusText(e.StatusCode)
}

func (e *StatusError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// HTTPStatus returns the HTTP status code associated with the error.
func (e *StatusError) HTTPStatus() int {
	if e == nil || e.StatusCode <= 0 {
		return http.StatusInternalServerError
	}
	return e.StatusCode
}

func BadRequest(code, msg string) *StatusError {
	return &StatusError{StatusCode: http.StatusBadRequest, Code: code, Message: msg}
}

func NotFound(code, msg string) *StatusError {
	return &StatusError{StatusCode: http.StatusNotFound, Code: code, Message: msg}
}

func Conflict(code, msg string) *StatusError {
	return &StatusError{StatusCode: http.StatusConflict, Code: code, Message: msg}
}

func Forbidden(code, msg string) *StatusError {
	return &StatusError{StatusCode: http.StatusForbidden, Code: code, Message: msg}
}

func Unprocessable(code, msg string) *StatusError {
	return &StatusError{StatusCode: http.StatusUnprocessableEntity, Code: code, Message: msg}
}

func Internal(code, msg string, err error) *StatusError {
	return &StatusError{StatusCode: http.StatusInternalServerError, Code: code, Message: msg, Err: err}
}

// StatusCodeOf extracts a StatusError's status code or returns fallback.
func StatusCodeOf(err error, fallback int) int {
	var se *StatusError
	if errors.As(err, &se) && se != nil && se.StatusCode > 0 {
		return se.StatusCode
	}
	return fallback
}
