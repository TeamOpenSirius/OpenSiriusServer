package protocol

import (
	"bytes"
	"fmt"

	"github.com/vmihailenco/msgpack/v5"
)

// UnmarshalMsgpack decodes MessagePack-CSharp Status arrays leniently:
// older MasterMemory tables encode [Vocal/Concentration, Expression, Concentration/Vocal] (3 ints)
// while LiveEngine.Models.Status declares a 4th TotalStatus field.
func (s *Status) UnmarshalMsgpack(data []byte) error {
	dec := msgpack.NewDecoder(bytes.NewReader(data))
	n, err := dec.DecodeArrayLen()
	if err != nil {
		return err
	}
	if n < 0 {
		return fmt.Errorf("Status: invalid array length %d", n)
	}
	for i := 0; i < n; i++ {
		switch i {
		case 0:
			v, err := dec.DecodeInt32()
			if err != nil {
				return err
			}
			s.Concentration = v
		case 1:
			v, err := dec.DecodeInt32()
			if err != nil {
				return err
			}
			s.Expression = v
		case 2:
			v, err := dec.DecodeInt32()
			if err != nil {
				return err
			}
			s.Vocal = v
		case 3:
			v, err := dec.DecodeInt32()
			if err != nil {
				return err
			}
			s.TotalStatus = v
		default:
			if err := dec.Skip(); err != nil {
				return err
			}
		}
	}
	if n == 3 {
		s.TotalStatus = s.Concentration + s.Expression + s.Vocal
	}
	return nil
}
