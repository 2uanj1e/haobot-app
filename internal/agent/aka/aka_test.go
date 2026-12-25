package aka

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"
)

func h(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func h16(t *testing.T, s string) (out [16]byte) { copy(out[:], h(t, s)); return }
func h6(t *testing.T, s string) (out [6]byte)   { copy(out[:], h(t, s)); return }
func h2(t *testing.T, s string) (out [2]byte)   { copy(out[:], h(t, s)); return }

// TS 35.208 V17.0.0 section 4.3.1 (test set 1) and 4.3.3 (test set 3).
var testSets = []struct {
	name                         string
	k, rand, sqn, amf, op, opc   string
	f1, f1s, f2, f3, f4, f5, f5s string
}{
	{"set1", "465b5ce8b199b49faa5f0a2ee238a6bc", "23553cbe9637a89d218ae64dae47bf35", "ff9bb4d0b607", "b9b9",
		"cdc202d5123e20f62b6d676ac72cb318", "cd63cb71954a9f4e48a5994e37a02baf",
		"4a9ffac354dfafb3", "01cfaf9ec4e871e9", "a54211d5e3ba50bf", "b40ba9a3c58b2a05bbf0d987b21bf8cb",
		"f769bcd751044604127672711c6d3441", "aa689c648370", "451e8beca43b"},
	{"set3", "fec86ba6eb707ed08905757b1bb44b8f", "9f7c8d021accf4db213ccff0c7f71a6a", "9d0277595ffc", "725c",
		"dbc59adcb6f9a0ef735477b7fadf8374", "1006020f0a478bf6b699f15c062e42b3",
		"9cabc3e99baf7281", "95814ba2b3044324", "8011c48c0c214ed2", "5dbdbb2954e8f3cde665b046179a5098",
		"59a92d3b476a0443487055cf88b2307b", "33484dc2136b", "deacdd848cc6"},
}

func TestMilenageTestSets(t *testing.T) {
	for _, ts := range testSets {
		t.Run(ts.name, func(t *testing.T) {
			k := h16(t, ts.k)
			opc := ComputeOPc(k, h16(t, ts.op))
			if got := hex.EncodeToString(opc[:]); got != ts.opc {
				t.Fatalf("OPc = %s, want %s", got, ts.opc)
			}
			v := Milenage(k, opc, h16(t, ts.rand), h6(t, ts.sqn), h2(t, ts.amf))
			for _, c := range []struct {
				name string
				got  []byte
				want string
			}{
				{"f1", v.MACA[:], ts.f1}, {"f1*", v.MACS[:], ts.f1s}, {"f2", v.RES[:], ts.f2},
				{"f3", v.CK[:], ts.f3}, {"f4", v.IK[:], ts.f4}, {"f5", v.AK[:], ts.f5}, {"f5*", v.AKS[:], ts.f5s},
			} {
				if got := hex.EncodeToString(c.got); got != c.want {
					t.Errorf("%s = %s, want %s", c.name, got, c.want)
				}
			}
		})
	}
}

func TestSoftSIM(t *testing.T) {
	ts := testSets[0]
	k, opc := h16(t, ts.k), h16(t, ts.opc)
	rand, sqn, amf := h16(t, ts.rand), h6(t, ts.sqn), h2(t, ts.amf)
	v := Milenage(k, opc, rand, sqn, amf)
	autn := MakeAUTN(sqn, v.AK, amf, v.MACA)
	sim := &SoftSIM{K: k, OPc: opc}

	res, err := sim.Authenticate(rand, autn)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(res.RES) != ts.f2 || hex.EncodeToString(res.CK) != ts.f3 || hex.EncodeToString(res.IK) != ts.f4 {
		t.Fatalf("result = %x %x %x", res.RES, res.CK, res.IK)
	}

	again, err := sim.Authenticate(rand, autn)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.AUTS) != 14 || again.RES != nil {
		t.Fatalf("replayed challenge = %+v, want AUTS", again)
	}
	got, err := ResyncSQN(k, opc, rand, again.AUTS)
	if err != nil {
		t.Fatal(err)
	}
	if got != 0xff9bb4d0b607 {
		t.Fatalf("resync SQN = %x", got)
	}

	bad := autn
	bad[15] ^= 1
	if _, err := sim.Authenticate(rand, bad); !errors.Is(err, ErrMACFailure) {
		t.Fatalf("bad MAC: err = %v", err)
	}
}

func TestAuthenticateAPDU(t *testing.T) {
	want := "00880081221000000000000000000000000000000000100000000000000000000000000000000000"
	if got := AuthenticateAPDU([16]byte{}, [16]byte{}); got != want {
		t.Fatalf("APDU = %s", got)
	}
}

func TestParseAuthenticate(t *testing.T) {
	res, ck, ik := bytes.Repeat([]byte{1}, 8), bytes.Repeat([]byte{2}, 16), bytes.Repeat([]byte{3}, 16)
	data := append([]byte{0xDB, 8}, res...)
	data = append(append(data, 16), ck...)
	data = append(append(data, 16), ik...)
	r, err := ParseAuthenticate(data, 0x9000)
	if err != nil || !bytes.Equal(r.RES, res) || !bytes.Equal(r.CK, ck) || !bytes.Equal(r.IK, ik) {
		t.Fatalf("success = %+v, %v", r, err)
	}

	auts := bytes.Repeat([]byte{4}, 14)
	r, err = ParseAuthenticate(append([]byte{0xDC, 14}, auts...), 0x9000)
	if err != nil || !bytes.Equal(r.AUTS, auts) {
		t.Fatalf("sync failure = %+v, %v", r, err)
	}

	if _, err := ParseAuthenticate(nil, 0x9862); !errors.Is(err, ErrMACFailure) {
		t.Fatalf("98 62: err = %v", err)
	}
	if _, err := ParseAuthenticate([]byte{0xDB, 8, 1, 2, 3}, 0x9000); err == nil {
		t.Fatal("truncated response accepted")
	}
}

func TestDigestRFC2617(t *testing.T) {
	got := DigestResponse(DigestInput{
		Username: "Mufasa", Realm: "testrealm@host.com", Nonce: "dcd98b7102dd2f0e8b11d0f600bfb0c093",
		URI: "/dir/index.html", Method: "GET", Qop: "auth", NC: "00000001", CNonce: "0a4f113b",
		Password: []byte("Circle Of Life"),
	})
	if got != "6629fae49393a05397450978507c4ef1" {
		t.Fatalf("response = %s", got)
	}
}

// The example of RFC 2069 2.4, which offers no qop, with the response the
// RFC's errata give for it.
func TestDigestWithoutQop(t *testing.T) {
	got := DigestResponse(DigestInput{
		Username: "Mufasa", Realm: "testrealm@host.com", Nonce: "dcd98b7102dd2f0e8b11d0f600bfb0c093",
		URI: "/dir/index.html", Method: "GET", Password: []byte("CircleOfLife"),
	})
	if got != "1949323746fe6a43ef61f9606e7febea" {
		t.Fatalf("response = %s", got)
	}
}

func TestParseNonce(t *testing.T) {
	rand := bytes.Repeat([]byte{0xAA}, 16)
	autn := bytes.Repeat([]byte{0xBB}, 16)
	nonce := base64.StdEncoding.EncodeToString(append(append(append([]byte{}, rand...), autn...), 'x', 'x'))
	r, a, err := ParseNonce(nonce)
	if err != nil || !bytes.Equal(r[:], rand) || !bytes.Equal(a[:], autn) {
		t.Fatalf("ParseNonce = %x %x %v", r, a, err)
	}
	if _, _, err := ParseNonce(base64.StdEncoding.EncodeToString(make([]byte, 20))); err == nil {
		t.Fatal("short nonce accepted")
	}
}
