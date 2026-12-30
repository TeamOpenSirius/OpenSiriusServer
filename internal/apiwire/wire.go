package apiwire

import (
	"bytes"
	"net/http"
	"reflect"

	mastergory "github.com/TeamOpenSirius/MasterGory"
	"github.com/gin-gonic/gin"
	"github.com/vmihailenco/msgpack/v5"
)

// ContentType is the game client's expected MessagePack MIME type.
const ContentType = "application/vnd.msgpack"

// Result models the 5-segment concatenated MessagePack response stream expected by the client:
//
//	faults[] + payload + updates[] + deletes[] + effects[]
type Result struct {
	StatusCode      int
	Faults          any
	Payload         any
	Updates         any
	Deletes         any
	Effects         any
	CompressPayload bool
	CompressUpdates bool
	CompressDeletes bool
	CompressEffects bool
}

var emptySlice = []any{}

// Encode serializes all five MessagePack segments into a single contiguous byte slice.
func (r Result) Encode() ([]byte, error) {
	var buf bytes.Buffer

	segments := []struct {
		value    any
		compress bool
	}{
		{orEmpty(r.Faults), false},
		{r.Payload, r.CompressPayload},
		{orEmpty(r.Updates), r.CompressUpdates},
		{orEmpty(r.Deletes), r.CompressDeletes},
		{orEmpty(r.Effects), r.CompressEffects},
	}

	for _, seg := range segments {
		raw, err := msgpack.Marshal(seg.value)
		if err != nil {
			return nil, err
		}
		if seg.compress {
			raw, err = mastergory.CompressLz4BlockArray(raw)
			if err != nil {
				return nil, err
			}
		}
		buf.Write(raw)
	}
	return buf.Bytes(), nil
}

// Write writes the encoded 5-segment MessagePack response to a Gin context.
func (r Result) Write(c *gin.Context) error {
	body, err := r.Encode()
	if err != nil {
		return err
	}
	status := r.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	c.Header("X-FM", "0")
	c.Data(status, ContentType, body)
	return nil
}

func orEmpty(v any) any {
	if v == nil {
		return emptySlice
	}
	value := reflect.ValueOf(v)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if value.IsNil() {
			return emptySlice
		}
	}
	return v
}
