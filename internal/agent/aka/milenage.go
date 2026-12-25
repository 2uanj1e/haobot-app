// Package aka implements the 3GPP AKA pieces the host IMS client and the
// simulated network need: the Milenage functions (TS 35.206), a software
// USIM for tests and the simulator, the USIM AUTHENTICATE command
// (TS 31.102) and the AKAv1-MD5 HTTP digest (RFC 3310).
package aka

import (
	"encoding/binary"

	"github.com/wmnsk/milenage"
)

// Vector holds every Milenage output for one RAND, SQN and AMF.
type Vector struct {
	MACA, MACS, RES [8]byte  // f1, f1*, f2
	CK, IK          [16]byte // f3, f4
	AK, AKS         [6]byte  // f5, f5*
}

// ComputeOPc derives OPc = E_K(OP) xor OP.
func ComputeOPc(k, op [16]byte) [16]byte {
	var out [16]byte
	b, err := milenage.ComputeOPc(k[:], op[:])
	if err != nil {
		panic("aka: " + err.Error()) // fixed-size inputs cannot fail
	}
	copy(out[:], b)
	return out
}

// Milenage computes f1, f1*, f2, f3, f4, f5 and f5* (TS 35.206) with
// github.com/wmnsk/milenage.
func Milenage(k, opc, rand [16]byte, sqn [6]byte, amf [2]byte) Vector {
	m := milenage.NewWithOPc(k[:], opc[:], rand[:], SQNValue(sqn), binary.BigEndian.Uint16(amf[:]))
	if err := m.ComputeAll(); err != nil {
		panic("aka: " + err.Error()) // fixed-size inputs cannot fail
	}
	var v Vector
	copy(v.MACA[:], m.MACA)
	copy(v.MACS[:], m.MACS)
	copy(v.RES[:], m.RES)
	copy(v.CK[:], m.CK)
	copy(v.IK[:], m.IK)
	copy(v.AK[:], m.AK)
	copy(v.AKS[:], m.AKS)
	return v
}

// MakeAUTN builds AUTN = (SQN xor AK) || AMF || MAC-A.
func MakeAUTN(sqn, ak [6]byte, amf [2]byte, maca [8]byte) [16]byte {
	var autn [16]byte
	for i := range sqn {
		autn[i] = sqn[i] ^ ak[i]
	}
	copy(autn[6:8], amf[:])
	copy(autn[8:16], maca[:])
	return autn
}

// SQNBytes encodes the low 48 bits of n big-endian.
func SQNBytes(n uint64) [6]byte {
	var b [6]byte
	for i := 5; i >= 0; i-- {
		b[i] = byte(n)
		n >>= 8
	}
	return b
}

// SQNValue decodes a 48-bit big-endian sequence number.
func SQNValue(b [6]byte) uint64 {
	var n uint64
	for _, x := range b {
		n = n<<8 | uint64(x)
	}
	return n
}
