//go:build !cgo

package opus

// Available says whether this build has the codec.
const Available = false

// Encoder is not available without cgo, nor is Decoder.
type Encoder struct{}

func NewEncoder(rate int) (*Encoder, error)          { return nil, ErrNoCodec }
func (*Encoder) Rate() int                           { return 0 }
func (*Encoder) Encode(frame []byte) ([]byte, error) { return nil, ErrNoCodec }
func (*Encoder) Close()                              {}

type Decoder struct{}

func NewDecoder() (*Decoder, error)                   { return nil, ErrNoCodec }
func (*Decoder) Decode(packet []byte) ([]byte, error) { return nil, ErrNoCodec }
func (*Decoder) Close()                               {}
