//go:build !cgo

package media

// NewAMR is not available without cgo.
func NewAMR(wideband bool, mode int) (Codec, error) { return nil, ErrNoCodec }
