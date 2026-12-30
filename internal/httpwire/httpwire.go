package httpwire

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"

	"github.com/TeamOpenSirius/OpenSiriusServer/internal/apiwire"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/auth"
	"github.com/TeamOpenSirius/OpenSiriusServer/internal/protocol"
	"github.com/gin-gonic/gin"
	"github.com/vmihailenco/msgpack/v5"
)

// WriteOK writes a 200 OK 5-segment MessagePack response.
func WriteOK(c *gin.Context, payload any, updates, deletes, effects any) {
	_ = apiwire.Result{
		StatusCode: http.StatusOK,
		Payload:    payload,
		Updates:    updates,
		Deletes:    deletes,
		Effects:    effects,
	}.Write(c)
}

// WriteOKCompressed writes a 200 OK 5-segment MessagePack response with optional compression.
func WriteOKCompressed(c *gin.Context, payload any, updates, deletes, effects any, compressPayload, compressUpdates bool) {
	_ = apiwire.Result{
		StatusCode:      http.StatusOK,
		Payload:         payload,
		Updates:         updates,
		Deletes:         deletes,
		Effects:         effects,
		CompressPayload: compressPayload,
		CompressUpdates: compressUpdates,
	}.Write(c)
}

// WriteOKWithStatus writes a payload with the given HTTP status and empty mutation segments.
func WriteOKWithStatus(c *gin.Context, statusCode int, payload any) {
	_ = apiwire.Result{
		StatusCode: statusCode,
		Payload:    payload,
		Updates:    []any{},
		Deletes:    []any{},
		Effects:    []any{},
	}.Write(c)
}

// WriteOKCompressedWithStatus writes a payload with status and optional compression.
func WriteOKCompressedWithStatus(c *gin.Context, statusCode int, payload any, updates, deletes, effects any, compressPayload, compressUpdates bool) {
	_ = apiwire.Result{
		StatusCode:      statusCode,
		Payload:         payload,
		Updates:         updates,
		Deletes:         deletes,
		Effects:         effects,
		CompressPayload: compressPayload,
		CompressUpdates: compressUpdates,
	}.Write(c)
}

// WriteFault writes a 5-segment MessagePack fault response.
func WriteFault(c *gin.Context, statusCode int, faultCode int32, message string) {
	if statusCode >= 400 {
		_ = c.Error(fmt.Errorf("fault %d: %s", faultCode, message))
	}
	_ = apiwire.Result{
		StatusCode: statusCode,
		Faults:     []any{[]any{faultCode, message}},
		Payload:    nil,
	}.Write(c)
}

// WriteEmptyPayloadError writes a status error with an empty list payload and empty mutation segments.
func WriteEmptyPayloadError(c *gin.Context, statusCode int) {
	WriteOKWithStatus(c, statusCode, []any{})
}

// WritePlainMsgPack writes a single uncompressed MessagePack object without the 5-segment envelope.
func WritePlainMsgPack(c *gin.Context, statusCode int, payload any) {
	body, err := msgpack.Marshal(payload)
	if err != nil {
		c.Status(statusCode)
		return
	}
	c.Data(statusCode, apiwire.ContentType, body)
}

// WriteBooleanFailure writes a BooleanResult{IsSuccess: false} payload with statusCode.
func WriteBooleanFailure(c *gin.Context, statusCode int) {
	WriteOKWithStatus(c, statusCode, &protocol.BooleanResult{IsSuccess: false})
}

// WritePlainBooleanFailure writes a raw MessagePack BooleanResult{IsSuccess: false} with statusCode.
func WritePlainBooleanFailure(c *gin.Context, statusCode int) {
	WritePlainMsgPack(c, statusCode, &protocol.BooleanResult{IsSuccess: false})
}

type problemDetails struct {
	Type    string              `json:"type"`
	Title   string              `json:"title"`
	Status  int                 `json:"status"`
	Errors  map[string][]string `json:"errors,omitempty"`
	TraceID string              `json:"traceId"`
}

// WriteStatusProblem writes an ASP.NET-style ProblemDetails response for a non-2xx status.
func WriteStatusProblem(c *gin.Context, statusCode int) {
	writeProblemJSON(c, statusCode, problemDetails{
		Type:    "https://tools.ietf.org/html/rfc9110#section-" + rfc9110Section(statusCode),
		Title:   http.StatusText(statusCode),
		Status:  statusCode,
		TraceID: newW3CTraceID(),
	})
}

// WriteValidationProblem writes an ASP.NET-style validation ProblemDetails response (HTTP 400).
func WriteValidationProblem(c *gin.Context, field, attemptedValue, reason string) {
	writeProblemJSON(c, http.StatusBadRequest, problemDetails{
		Type:   "https://tools.ietf.org/html/rfc9110#section-15.5.1",
		Title:  "One or more validation errors occurred.",
		Status: http.StatusBadRequest,
		Errors: map[string][]string{
			field: {fmt.Sprintf("The value '%s' is %s.", attemptedValue, reason)},
		},
		TraceID: newW3CTraceID(),
	})
}

func writeProblemJSON(c *gin.Context, statusCode int, problem problemDetails) {
	body, err := json.Marshal(problem)
	if err != nil {
		c.Status(statusCode)
		return
	}
	c.Data(statusCode, "application/problem+json; charset=utf-8", body)
}

func rfc9110Section(statusCode int) string {
	switch statusCode {
	case http.StatusBadRequest:
		return "15.5.1"
	case http.StatusForbidden:
		return "15.5.4"
	case http.StatusNotFound:
		return "15.5.5"
	case http.StatusConflict:
		return "15.5.10"
	case http.StatusUnprocessableEntity:
		return "15.5.21"
	case http.StatusInternalServerError:
		return "15.6.1"
	default:
		return "15"
	}
}

func newW3CTraceID() string {
	var traceID [16]byte
	var spanID [8]byte
	if _, err := rand.Read(traceID[:]); err != nil {
		return "00-00000000000000000000000000000000-0000000000000000-00"
	}
	if _, err := rand.Read(spanID[:]); err != nil {
		return "00-00000000000000000000000000000000-0000000000000000-00"
	}
	return fmt.Sprintf("00-%x-%x-00", traceID[:], spanID[:])
}

// ParseRouteInt64 parses a positive int64 route parameter.
func ParseRouteInt64(c *gin.Context, name string) (int64, bool) {
	v, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

// ParseRouteInt32 parses a positive int32 route parameter.
func ParseRouteInt32(c *gin.Context, name string) (int32, bool) {
	v, err := strconv.ParseInt(c.Param(name), 10, 32)
	if err != nil || v <= 0 {
		return 0, false
	}
	return int32(v), true
}

// ParseRouteInt32AllowZero parses an int32 route parameter, allowing zero.
func ParseRouteInt32AllowZero(c *gin.Context, name string) (int32, bool) {
	v, err := strconv.ParseInt(c.Param(name), 10, 32)
	if err != nil {
		return 0, false
	}
	return int32(v), true
}

// ParseQueryInt64 parses a required positive int64 query parameter.
func ParseQueryInt64(c *gin.Context, name string) (int64, bool) {
	raw := c.Query(name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

// ParseQueryInt32 parses a required int32 query parameter.
func ParseQueryInt32(c *gin.Context, name string) (int32, bool) {
	raw := c.Query(name)
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return 0, false
	}
	return int32(v), true
}

// MatchOptionalQueryInt64 returns true when query is absent/empty or equals expected.
func MatchOptionalQueryInt64(c *gin.Context, name string, expected int64) bool {
	raw := c.Query(name)
	if raw == "" {
		return true
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	return err == nil && v == expected
}

// MatchOptionalQueryInt32 returns true when query is absent/empty or equals expected.
func MatchOptionalQueryInt32(c *gin.Context, name string, expected int32) bool {
	raw := c.Query(name)
	if raw == "" {
		return true
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	return err == nil && int32(v) == expected
}

// MatchRouteAndOptionalQueryInt64 parses a positive route int64 and matches it against an optional query parameter.
func MatchRouteAndOptionalQueryInt64(c *gin.Context, paramName, queryName string) (int64, bool) {
	routeVal, ok := ParseRouteInt64(c, paramName)
	if !ok || !MatchOptionalQueryInt64(c, queryName, routeVal) {
		return 0, false
	}
	return routeVal, true
}

// BindMsgPackBody decodes a JSON, plain MessagePack, or LZ4 MessagePack request body into T.
func BindMsgPackBody[T any](c *gin.Context) (T, error) {
	return apiwire.ReadRequest[T](c)
}

// ErrEmptyBody indicates that a required request body was absent or decoded to nil.
var ErrEmptyBody = errors.New("empty request body")

// BindRequiredMsgPackBody decodes the request body, rejecting empty bodies and nil pointers.
func BindRequiredMsgPackBody[T any](c *gin.Context) (T, error) {
	var zero T
	if c.Request == nil || c.Request.Body == nil || c.Request.ContentLength == 0 {
		return zero, ErrEmptyBody
	}
	v, err := BindMsgPackBody[T](c)
	if err != nil {
		return zero, err
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return zero, ErrEmptyBody
	}
	return v, nil
}

// MustPrincipal extracts the authenticated Principal or writes 401 and returns false.
func MustPrincipal(c *gin.Context) (auth.Principal, bool) {
	p, ok := auth.GetPrincipal(c)
	if !ok {
		c.AbortWithStatus(http.StatusUnauthorized)
		return auth.Principal{}, false
	}
	return p, true
}
