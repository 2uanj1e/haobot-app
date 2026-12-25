package aka

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// AuthenticateAPDU is the USIM AUTHENTICATE command for the 3G context
// (TS 31.102 7.1.2) with RAND and AUTN, as upper-case hex for AT+CSIM.
func AuthenticateAPDU(rand, autn [16]byte) string {
	return strings.ToUpper("0088008122" + "10" + hex.EncodeToString(rand[:]) + "10" + hex.EncodeToString(autn[:]) + "00")
}

// ParseAuthenticate reads the response data and status word of
// AUTHENTICATE: tag DB carries RES, CK and IK; tag DC carries AUTS. 91xx is
// 9000 from a card that has a toolkit command waiting.
func ParseAuthenticate(data []byte, sw uint16) (Result, error) {
	switch {
	case sw == 0x9862:
		return Result{}, ErrMACFailure
	case sw != 0x9000 && sw>>8 != 0x91:
		return Result{}, fmt.Errorf("SIM 鉴权失败（状态字 %04X）", sw)
	case len(data) == 0:
		return Result{}, errors.New("SIM 鉴权没有返回数据")
	}
	fields := func(b []byte, n int) ([][]byte, error) {
		var out [][]byte
		for i := 0; i < n; i++ {
			if len(b) == 0 {
				return nil, errors.New("SIM 鉴权返回的数据不完整")
			}
			l := int(b[0])
			if len(b) < 1+l {
				return nil, errors.New("SIM 鉴权返回的数据不完整")
			}
			out = append(out, b[1:1+l])
			b = b[1+l:]
		}
		return out, nil
	}
	switch data[0] {
	case 0xDB:
		f, err := fields(data[1:], 3)
		if err != nil {
			return Result{}, err
		}
		if len(f[1]) != 16 || len(f[2]) != 16 || len(f[0]) < 4 {
			return Result{}, errors.New("SIM 鉴权返回的长度不对")
		}
		return Result{RES: f[0], CK: f[1], IK: f[2]}, nil
	case 0xDC:
		f, err := fields(data[1:], 1)
		if err != nil {
			return Result{}, err
		}
		if len(f[0]) != 14 {
			return Result{}, errors.New("SIM 返回的 AUTS 长度不对")
		}
		return Result{AUTS: f[0]}, nil
	}
	return Result{}, fmt.Errorf("SIM 鉴权返回了不认识的标记 %02X", data[0])
}
