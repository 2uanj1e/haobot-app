//go:build !(evs && cgo)

package media

func openEVS(mode, rate int) (Codec, error) { return nil, ErrNoEVS }
