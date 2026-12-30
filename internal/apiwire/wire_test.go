package apiwire

import (
	"bytes"
	"testing"

	mastergory "github.com/TeamOpenSirius/MasterGory"
	"github.com/vmihailenco/msgpack/v5"
)

func TestResultEncodeFiveSegments(t *testing.T) {
	res := Result{
		Payload:         map[string]any{"ok": true, "msg": "hello hello hello hello hello"},
		CompressPayload: true,
	}
	raw, err := res.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	dec := msgpack.NewDecoder(bytes.NewReader(raw))
	for i := 0; i < 5; i++ {
		seg, err := dec.DecodeRaw()
		if err != nil {
			t.Fatalf("decode segment %d: %v", i, err)
		}
		if i == 1 {
			uncomp, err := mastergory.DecompressLz4Ext(seg)
			if err != nil {
				t.Fatalf("decompress payload: %v", err)
			}
			var m map[string]any
			if err := msgpack.Unmarshal(uncomp, &m); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if ok, _ := m["ok"].(bool); !ok {
				t.Fatalf("unexpected payload: %+v", m)
			}
		}
	}
}
