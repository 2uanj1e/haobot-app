// Package imsnet runs the host's own IPv6 network on the module's ims
// connection: a gVisor TCP/IP stack over raw IP packets, with the IPsec ESP
// transport-mode protection that IMS registration sets up (3GPP TS 33.203).
package imsnet

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
)

// AuthAlg is an ESP integrity algorithm.
type AuthAlg int

const (
	HMACSHA196 AuthAlg = iota + 1
	HMACMD596
)

// EncAlg is an ESP encryption algorithm.
type EncAlg int

const (
	EncNull EncAlg = iota + 1
	EncAESCBC
)

// ParseAlgs reads the alg and ealg parameters of a Security-Server header.
// A missing ealg means null encryption.
func ParseAlgs(alg, ealg string) (AuthAlg, EncAlg, error) {
	var a AuthAlg
	switch strings.ToLower(strings.TrimSpace(alg)) {
	case "hmac-sha-1-96":
		a = HMACSHA196
	case "hmac-md5-96":
		a = HMACMD596
	default:
		return 0, 0, fmt.Errorf("不支持的完整性算法 %q", alg)
	}
	switch strings.ToLower(strings.TrimSpace(ealg)) {
	case "", "null":
		return a, EncNull, nil
	case "aes-cbc":
		return a, EncAESCBC, nil
	}
	return 0, 0, fmt.Errorf("不支持的加密算法 %q", ealg)
}

// ESPKeys derives the ESP keys from the AKA result (TS 33.203 annex I):
// HMAC-MD5-96 uses IK, HMAC-SHA-1-96 uses IK followed by 32 zero bits,
// AES-CBC uses CK.
func ESPKeys(ck, ik []byte, a AuthAlg, e EncAlg) (authKey, encKey []byte) {
	switch a {
	case HMACMD596:
		authKey = append([]byte(nil), ik...)
	case HMACSHA196:
		authKey = append(append([]byte(nil), ik...), 0, 0, 0, 0)
	}
	if e == EncAESCBC {
		encKey = append([]byte(nil), ck...)
	}
	return authKey, encKey
}

// SA is one direction of a security association. Local and Remote are the
// addresses and ports it protects; an inbound SA is found by SPI.
type SA struct {
	SPI     uint32
	Inbound bool
	Local   netip.AddrPort
	Remote  netip.AddrPort
	Auth    AuthAlg
	Enc     EncAlg
	AuthKey []byte
	EncKey  []byte
}

var (
	ErrUnprotected = errors.New("发往受保护端口的包没有经过 IPsec")
	ErrBadICV      = errors.New("IPsec 校验不对")
	ErrReplay      = errors.New("IPsec 包重复或太旧")
	ErrUnknownSPI  = errors.New("没有这个 IPsec 安全关联")
	ErrNoSA        = errors.New("受保护端口发出的包找不到 IPsec 安全关联")
	errMalformed   = errors.New("IPsec 包格式不对")
	errProtocol    = errors.New("不收的 IPv6 包：别的协议，或者 IPsec、分片在别的扩展头后面")
)

const (
	ipv6Header  = 40
	icvLen      = 12
	protoTCP    = 6
	protoUDP    = 17
	protoESP    = 50
	protoICMPv6 = 58
	protoNone   = 59 // no next header
	replayBits  = 64
)

type saState struct {
	SA
	block  cipher.Block
	seq    uint32 // last sequence number sent
	top    uint32 // highest sequence number received
	bitmap uint64 // received numbers top, top-1, ...
}

func (s *saState) mac() hash.Hash {
	if s.Auth == HMACMD596 {
		return hmac.New(md5.New, s.AuthKey)
	}
	return hmac.New(sha1.New, s.AuthKey)
}

func (s *saState) icv(data []byte) []byte {
	h := s.mac()
	h.Write(data)
	return h.Sum(nil)[:icvLen]
}

func (s *saState) replayOK(seq uint32) bool {
	switch {
	case seq == 0:
		return false
	case seq > s.top:
		return true
	case s.top-seq >= replayBits:
		return false
	}
	return s.bitmap&(1<<(s.top-seq)) == 0
}

func (s *saState) markSeen(seq uint32) {
	if seq > s.top {
		shift := seq - s.top
		if shift >= replayBits {
			s.bitmap = 1
		} else {
			s.bitmap = s.bitmap<<shift | 1
		}
		s.top = seq
		return
	}
	s.bitmap |= 1 << (s.top - seq)
}

// SADB holds the security associations of one host. Safe for concurrent
// use.
type SADB struct {
	mu      sync.Mutex
	out     []*saState // newest last
	in      map[uint32]*saState
	retired map[flow]time.Time // where outbound SAs have gone, and since when
}

type flow struct{ local, remote netip.AddrPort }

// retiredFor is how long nothing goes where an outbound SA has gone, nor in
// the clear anywhere from its port. TCP may still have things to say, even
// whole requests that were never acknowledged, and goes on trying for some
// 20 minutes.
const retiredFor = 30 * time.Minute

// NewSADB returns an empty database.
func NewSADB() *SADB {
	return &SADB{in: make(map[uint32]*saState), retired: make(map[flow]time.Time)}
}

// Add installs an SA. An outbound SA added later wins over an older one
// with the same addresses and ports.
func (db *SADB) Add(sa SA) error {
	switch {
	case sa.Auth == HMACMD596 && len(sa.AuthKey) != 16, sa.Auth == HMACSHA196 && len(sa.AuthKey) != 20:
		return errors.New("IPsec 完整性密钥长度不对")
	case sa.Auth != HMACMD596 && sa.Auth != HMACSHA196:
		return errors.New("没有设 IPsec 完整性算法")
	case sa.Enc != EncNull && sa.Enc != EncAESCBC:
		return errors.New("没有设 IPsec 加密算法")
	}
	st := &saState{SA: sa}
	if sa.Enc == EncAESCBC {
		block, err := aes.NewCipher(sa.EncKey)
		if err != nil || len(sa.EncKey) != 16 {
			return errors.New("IPsec 加密密钥长度不对")
		}
		st.block = block
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if sa.Inbound {
		db.in[sa.SPI] = st
	} else {
		db.out = append(db.out, st)
	}
	return nil
}

// Remove deletes an SA.
func (db *SADB) Remove(spi uint32, inbound bool) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if inbound {
		delete(db.in, spi)
		return
	}
	for i, st := range db.out {
		if st.SPI == spi {
			db.out = append(db.out[:i:i], db.out[i+1:]...)
			maps.DeleteFunc(db.retired, func(_ flow, since time.Time) bool { return time.Since(since) > retiredFor })
			db.retired[flow{st.Local, st.Remote}] = time.Now()
			return
		}
	}
}

// Len reports how many SAs are installed.
func (db *SADB) Len() int {
	db.mu.Lock()
	defer db.mu.Unlock()
	return len(db.out) + len(db.in)
}

// upper returns what an IPv6 packet carries and where it starts, past the
// hop-by-hop, routing and destination options headers.
func upper(pkt []byte) (proto byte, at int) {
	proto, at = pkt[6], ipv6Header
	for (proto == 0 || proto == 43 || proto == 60) && len(pkt) >= at+2 {
		proto, at = pkt[at], at+8*(1+int(pkt[at+1]))
	}
	return proto, at
}

// transport returns the addresses and ports of a TCP or UDP packet.
func transport(pkt []byte) (src, dst netip.AddrPort, proto byte, ok bool) {
	if len(pkt) < ipv6Header || pkt[0]>>4 != 6 {
		return src, dst, 0, false
	}
	proto, at := upper(pkt)
	if proto != protoTCP && proto != protoUDP || len(pkt) < at+4 {
		return src, dst, proto, false
	}
	src = netip.AddrPortFrom(netip.AddrFrom16([16]byte(pkt[8:24])), binary.BigEndian.Uint16(pkt[at:]))
	dst = netip.AddrPortFrom(netip.AddrFrom16([16]byte(pkt[24:40])), binary.BigEndian.Uint16(pkt[at+2:]))
	return src, dst, proto, true
}

// Outbound protects a whole packet the host sends when an SA covers it;
// anything else goes out unchanged, but for what is left over from an SA
// that is gone: that is nil.
func (db *SADB) Outbound(pkt []byte) ([]byte, error) {
	src, dst, proto, ok := transport(pkt)
	if !ok {
		return pkt, nil
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	var st *saState
	for i := len(db.out) - 1; i >= 0; i-- {
		if db.out[i].Local == src && db.out[i].Remote == dst {
			st = db.out[i]
			break
		}
	}
	if st == nil {
		live := slices.ContainsFunc(db.out, func(sa *saState) bool { return sa.Local == src })
		for f, since := range db.retired {
			if f.local == src && (f.remote == dst || !live) && time.Since(since) <= retiredFor {
				return nil, nil
			}
		}
		if live {
			return nil, ErrNoSA // a protected port never sends in the clear
		}
		return pkt, nil
	}

	payload := pkt[ipv6Header:]
	block, ivLen := 4, 0
	if st.Enc == EncAESCBC {
		block, ivLen = aes.BlockSize, aes.BlockSize
	}
	padLen := (block - (len(payload)+2)%block) % block
	plain := make([]byte, len(payload)+padLen+2)
	copy(plain, payload)
	for i := 0; i < padLen; i++ {
		plain[len(payload)+i] = byte(i + 1)
	}
	plain[len(plain)-2], plain[len(plain)-1] = byte(padLen), proto

	esp := make([]byte, 8+ivLen+len(plain)+icvLen)
	st.seq++
	binary.BigEndian.PutUint32(esp, st.SPI)
	binary.BigEndian.PutUint32(esp[4:], st.seq)
	if st.Enc == EncAESCBC {
		iv := esp[8 : 8+ivLen]
		if _, err := rand.Read(iv); err != nil {
			return nil, err
		}
		cipher.NewCBCEncrypter(st.block, iv).CryptBlocks(esp[8+ivLen:], plain)
	} else {
		copy(esp[8:], plain)
	}
	n := len(esp) - icvLen
	copy(esp[n:], st.icv(esp[:n]))

	out := make([]byte, ipv6Header+len(esp))
	copy(out, pkt[:ipv6Header])
	binary.BigEndian.PutUint16(out[4:], uint16(len(esp)))
	out[6] = protoESP
	copy(out[ipv6Header:], esp)
	return out, nil
}

// Inbound checks and removes ESP from a received packet, which must be
// whole. Plain TCP or UDP to a port an inbound SA protects is refused; other
// packets pass.
func (db *SADB) Inbound(pkt []byte) ([]byte, error) {
	if len(pkt) < ipv6Header || pkt[0]>>4 != 6 {
		return pkt, nil
	}
	if pkt[6] != protoESP {
		// Only what is looked into may pass: gVisor might find its way to a
		// protected port through anything else.
		switch proto, _ := upper(pkt); proto {
		case protoTCP, protoUDP, protoICMPv6, protoNone:
		default:
			return nil, errProtocol
		}
		if _, dst, _, ok := transport(pkt); ok {
			db.mu.Lock()
			defer db.mu.Unlock()
			for _, st := range db.in {
				if st.Local == dst {
					return nil, ErrUnprotected
				}
			}
		}
		return pkt, nil
	}

	size := int(binary.BigEndian.Uint16(pkt[4:]))
	if len(pkt) < ipv6Header+size || size < 8+icvLen {
		return nil, errMalformed
	}
	esp := pkt[ipv6Header : ipv6Header+size]
	db.mu.Lock()
	defer db.mu.Unlock()
	st := db.in[binary.BigEndian.Uint32(esp)]
	if st == nil || st.Local.Addr() != netip.AddrFrom16([16]byte(pkt[24:40])) {
		return nil, ErrUnknownSPI
	}
	n := len(esp) - icvLen
	if subtle.ConstantTimeCompare(st.icv(esp[:n]), esp[n:]) != 1 {
		return nil, ErrBadICV
	}
	seq := binary.BigEndian.Uint32(esp[4:])
	if !st.replayOK(seq) {
		return nil, ErrReplay
	}

	body := esp[8:n]
	var plain []byte
	if st.Enc == EncAESCBC {
		if len(body) < 2*aes.BlockSize || len(body)%aes.BlockSize != 0 {
			return nil, errMalformed
		}
		plain = make([]byte, len(body)-aes.BlockSize)
		cipher.NewCBCDecrypter(st.block, body[:aes.BlockSize]).CryptBlocks(plain, body[aes.BlockSize:])
	} else {
		plain = body
	}
	if len(plain) < 2 {
		return nil, errMalformed
	}
	padLen, proto := int(plain[len(plain)-2]), plain[len(plain)-1]
	if padLen+2 > len(plain) || (proto != protoTCP && proto != protoUDP) {
		return nil, errMalformed
	}
	inner := plain[:len(plain)-2-padLen]
	for i, b := range plain[len(inner) : len(plain)-2] {
		if b != byte(i+1) {
			return nil, errMalformed
		}
	}

	out := make([]byte, ipv6Header+len(inner))
	copy(out, pkt[:ipv6Header])
	binary.BigEndian.PutUint16(out[4:], uint16(len(inner)))
	out[6] = proto
	copy(out[ipv6Header:], inner)
	src, dst, _, ok := transport(out)
	if !ok || src != st.Remote || dst != st.Local {
		return nil, errMalformed
	}
	st.markSeen(seq)
	return out, nil
}
