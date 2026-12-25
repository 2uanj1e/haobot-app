package imsnet

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"time"
)

// ESP protects whole packets: what gVisor splits is put back together before
// it is protected and split again after, and what the network split is put
// back together before it is checked (RFC 4303 3.3.4, 3.4.1). gVisor cannot
// do either, since it is on the far side of ESP.

const (
	protoFragment = 44
	fragHeader    = 8

	maxPartial  = 16               // packets waiting for the rest at a time
	partialLife = 60 * time.Second // RFC 8200 4.5
)

var errFragment = errors.New("IPv6 分片格式不对")

type fragKey struct {
	src, dst [16]byte
	id       uint32
}

type piece struct {
	at   int
	data []byte
}

// partial is a packet some of whose fragments have come.
type partial struct {
	header []byte // of the first fragment, once it came
	next   byte   // what the packet carries
	size   int    // of the fragmentable part, or -1 until the last fragment came
	have   int
	pieces []piece // by offset
	since  time.Time
}

// reassembler puts fragmented packets back together. Not safe for
// concurrent use.
type reassembler struct {
	waiting map[fragKey]*partial
	lost    int // packets given up on
}

// add takes a packet and returns it when it is whole, a fragment's packet
// when the fragment completes it, or nil while the rest is missing.
func (r *reassembler) add(pkt []byte) ([]byte, error) {
	if len(pkt) < ipv6Header || pkt[0]>>4 != 6 || pkt[6] != protoFragment {
		return pkt, nil
	}
	size := int(binary.BigEndian.Uint16(pkt[4:]))
	if len(pkt) < ipv6Header+size || size <= fragHeader {
		return nil, errFragment
	}
	data := pkt[ipv6Header+fragHeader : ipv6Header+size]
	word := binary.BigEndian.Uint16(pkt[42:])
	at, more := int(word&^7), word&1 != 0
	if more && len(data)%8 != 0 || at+len(data) > 65535 {
		return nil, errFragment
	}
	if at == 0 && !more { // in one piece all the same (RFC 6946)
		return whole(pkt[:ipv6Header], pkt[40], data), nil
	}

	key := fragKey{[16]byte(pkt[8:24]), [16]byte(pkt[24:40]), binary.BigEndian.Uint32(pkt[44:])}
	p := r.waiting[key]
	if p == nil {
		r.makeRoom()
		p = &partial{size: -1, since: time.Now()}
		if r.waiting == nil {
			r.waiting = map[fragKey]*partial{}
		}
		r.waiting[key] = p
	}
	i, again := slices.BinarySearchFunc(p.pieces, at, func(x piece, at int) int { return x.at - at })
	if again && bytes.Equal(p.pieces[i].data, data) {
		return nil, nil // sent twice
	}
	end := at + len(data)
	if again || i > 0 && p.pieces[i-1].at+len(p.pieces[i-1].data) > at || i < len(p.pieces) && p.pieces[i].at < end ||
		p.size >= 0 && end > p.size || !more && len(p.pieces) > i {
		delete(r.waiting, key) // overlapping ones spoil the packet (RFC 5722)
		return nil, errFragment
	}
	p.pieces = slices.Insert(p.pieces, i, piece{at, bytes.Clone(data)})
	p.have += len(data)
	if at == 0 {
		p.header, p.next = bytes.Clone(pkt[:ipv6Header]), pkt[40]
	}
	if !more {
		p.size = end
	}
	if p.have != p.size {
		return nil, nil
	}
	delete(r.waiting, key)
	parts := make([][]byte, len(p.pieces))
	for i, x := range p.pieces {
		parts[i] = x.data
	}
	return whole(p.header, p.next, parts...), nil
}

// makeRoom gives up on the packets that have waited too long, and on the
// oldest one when there are too many.
func (r *reassembler) makeRoom() {
	var oldest fragKey
	var since time.Time
	for k, p := range r.waiting {
		if time.Since(p.since) > partialLife {
			delete(r.waiting, k)
			r.lost++
		} else if since.IsZero() || p.since.Before(since) {
			oldest, since = k, p.since
		}
	}
	if len(r.waiting) >= maxPartial {
		delete(r.waiting, oldest)
		r.lost++
	}
}

// whole builds an unfragmented packet.
func whole(header []byte, next byte, parts ...[]byte) []byte {
	out := append(bytes.Clone(header), bytes.Join(parts, nil)...)
	binary.BigEndian.PutUint16(out[4:], uint16(len(out)-ipv6Header))
	out[6] = next
	return out
}

// split cuts a packet without extension headers into fragments of at most
// mtu bytes, or returns it as it is when it fits.
func split(pkt []byte, mtu int, id uint32) [][]byte {
	if len(pkt) <= mtu {
		return [][]byte{pkt}
	}
	step := (mtu - ipv6Header - fragHeader) &^ 7
	data := pkt[ipv6Header:]
	var out [][]byte
	for at := 0; at < len(data); at += step {
		end := min(at+step, len(data))
		f := make([]byte, ipv6Header+fragHeader, ipv6Header+fragHeader+end-at)
		copy(f, pkt[:ipv6Header])
		binary.BigEndian.PutUint16(f[4:], uint16(fragHeader+end-at))
		f[6], f[40] = protoFragment, pkt[6]
		word := uint16(at)
		if end < len(data) {
			word |= 1
		}
		binary.BigEndian.PutUint16(f[42:], word)
		binary.BigEndian.PutUint32(f[44:], id)
		out = append(out, append(f, data[at:end]...))
	}
	return out
}
