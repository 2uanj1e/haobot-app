package aka

import (
	"crypto/subtle"
	"errors"
	"sync"

	"github.com/wmnsk/milenage"
)

// ErrMACFailure means the USIM rejected the network's AUTN (status 98 62).
var ErrMACFailure = errors.New("SIM 拒绝了鉴权数据")

// Result is what a USIM returns for AUTHENTICATE: RES, CK and IK on success,
// or AUTS when the sequence number was not fresh.
type Result struct {
	RES, CK, IK []byte
	AUTS        []byte
}

// SoftSIM is a software USIM with a Milenage key. It keeps the highest
// sequence number it accepted and asks for resynchronisation on anything not
// newer. Safe for concurrent use.
type SoftSIM struct {
	K, OPc [16]byte

	mu  sync.Mutex
	SQN uint64
}

// Authenticate runs the USIM side of AKA for one challenge.
func (s *SoftSIM) Authenticate(rand, autn [16]byte) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// AK does not depend on SQN or AMF.
	ak := Milenage(s.K, s.OPc, rand, [6]byte{}, [2]byte{}).AK
	var sqn [6]byte
	for i := range sqn {
		sqn[i] = autn[i] ^ ak[i]
	}
	var amf [2]byte
	copy(amf[:], autn[6:8])
	v := Milenage(s.K, s.OPc, rand, sqn, amf)
	if subtle.ConstantTimeCompare(v.MACA[:], autn[8:16]) != 1 {
		return Result{}, ErrMACFailure
	}
	if SQNValue(sqn) <= s.SQN {
		auts, err := milenage.NewWithOPc(s.K[:], s.OPc[:], rand[:], s.SQN, 0).GenerateAUTS()
		if err != nil {
			return Result{}, err
		}
		return Result{AUTS: auts}, nil
	}
	s.SQN = SQNValue(sqn)
	return Result{RES: v.RES[:], CK: v.CK[:], IK: v.IK[:]}, nil
}

// SetSQN replaces the highest accepted sequence number.
func (s *SoftSIM) SetSQN(n uint64) {
	s.mu.Lock()
	s.SQN = n
	s.mu.Unlock()
}

// ResyncSQN recovers the USIM's sequence number from AUTS on the network
// side, checking MAC-S.
func ResyncSQN(k, opc, rand [16]byte, auts []byte) (uint64, error) {
	if len(auts) != 14 {
		return 0, errors.New("AUTS 长度不对")
	}
	aks := Milenage(k, opc, rand, [6]byte{}, [2]byte{}).AKS
	var ms [6]byte
	for i := range ms {
		ms[i] = auts[i] ^ aks[i]
	}
	v := Milenage(k, opc, rand, ms, [2]byte{})
	if subtle.ConstantTimeCompare(v.MACS[:], auts[6:14]) != 1 {
		return 0, errors.New("AUTS 校验不对")
	}
	return SQNValue(ms), nil
}
