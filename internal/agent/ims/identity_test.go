package ims

import (
	"strings"
	"testing"
)

func TestIdentity(t *testing.T) {
	id := Identity{IMSI: "460000000001001", IMEI: "866000000001001"}
	if err := id.check(); err != nil {
		t.Fatal(err)
	}
	if got := id.Domain(); got != "ims.mnc000.mcc460.3gppnetwork.org" {
		t.Fatalf("domain %q", got)
	}
	if got := id.IMPI(); got != "460000000001001@ims.mnc000.mcc460.3gppnetwork.org" {
		t.Fatalf("IMPI %q", got)
	}
	if got := id.IMPU(); got != "sip:460000000001001@ims.mnc000.mcc460.3gppnetwork.org" {
		t.Fatalf("IMPU %q", got)
	}
	if got := id.Instance(); got != "urn:gsma:imei:86600000-000100-0" {
		t.Fatalf("instance %q", got)
	}
	cm := Identity{IMSI: "460011234567890", IMEI: "866000000001001"}
	if got := cm.Domain(); got != "ims.mnc001.mcc460.3gppnetwork.org" {
		t.Fatalf("2-digit MNC: %q", got)
	}
	us := Identity{IMSI: "310150123456789", IMEI: "866000000001001", MNCLen: 3}
	if got := us.Domain(); got != "ims.mnc150.mcc310.3gppnetwork.org" {
		t.Fatalf("3-digit MNC: %q", got)
	}
	for _, bad := range []Identity{
		{IMSI: "46000x000001001", IMEI: "866000000001001"},
		{IMSI: "460000000001001", IMEI: "8660"},
		{IMSI: "", IMEI: "866000000001001"},
		{IMSI: "460000000001001", IMEI: "866000000001001", MNCLen: 4},
	} {
		if bad.check() == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestIdentityWithISIM(t *testing.T) {
	base := Identity{IMSI: "460000000001001", IMEI: "866000000001001"}
	const impi, home, impu = "8613800001001@gd.ims.example.org", "gd.ims.example.org", "sip:+8613800001001@gd.ims.example.org"
	id, err := base.WithISIM(impi, home, []string{"tel:+8613800001001", impu, "sip:other@gd.ims.example.org"})
	if err != nil || id.check() != nil {
		t.Fatalf("%v, %v", err, id.check())
	}
	if id.IMPI() != impi || id.Domain() != home || id.IMPU() != impu {
		t.Fatalf("identities %q %q %q", id.IMPI(), id.Domain(), id.IMPU())
	}
	if id.IMSI != base.IMSI || id.Instance() != base.Instance() {
		t.Fatalf("%+v", id)
	}
	if id, err = base.WithISIM(impi, "", []string{impu}); err != nil || id.Domain() != home {
		t.Fatalf("blank domain: %q, %v", id.Domain(), err)
	}
	for _, uri := range []string{"sip:" + home, "SIP:" + home, "sips:" + home + ":5061", "sip:" + home + ";lr"} {
		if id, err = base.WithISIM(impi, uri, []string{impu}); err != nil || id.Domain() != home {
			t.Fatalf("domain %q: %q, %v", uri, id.Domain(), err)
		}
	}
	for name, bad := range map[string]struct {
		impi, home string
		impus      []string
	}{
		"no IMPI":         {"", home, []string{impu}},
		"IMPI no realm":   {"8613800001001", home, []string{impu}},
		"IMPI quote":      {`86138"00001001@gd.ims.example.org`, home, []string{impu}},
		"IMPI newline":    {"8613800001001@gd.ims\r\nX: y", home, []string{impu}},
		"bad domain":      {impi, "gd.ims example", []string{impu}},
		"no IMPU":         {impi, home, nil},
		"only tel":        {impi, home, []string{"tel:+8613800001001"}},
		"IMPU no user":    {impi, home, []string{"sip:gd.ims.example.org"}},
		"IMPU header end": {impi, home, []string{"sip:+8613800001001@gd.ims.example.org>\r\nX: y"}},
	} {
		got, err := base.WithISIM(bad.impi, bad.home, bad.impus)
		if err == nil {
			t.Errorf("%s accepted", name)
			continue
		}
		if got != base {
			t.Errorf("%s: identity changed to %+v", name, got)
		}
		if strings.Contains(err.Error(), "13800001001") {
			t.Errorf("%s: error quotes the identity: %v", name, err)
		}
	}
}

func TestClientOfferAndChoice(t *testing.T) {
	offer := clientOffer(4096, 4097, 31000, 31001)
	ms := parseMechanisms([]string{offer})
	if len(ms) != 4 {
		t.Fatalf("%d mechanisms in %q", len(ms), offer)
	}
	for i, m := range ms {
		if m.alg != offerAlgs[i][0] || m.ealg != offerAlgs[i][1] || m.spiC != 4096 || m.spiS != 4097 || m.portC != 31000 || m.portS != 31001 {
			t.Fatalf("mechanism %d: %+v", i, m)
		}
	}
	server := parseMechanisms([]string{
		"ipsec-3gpp;q=0.1;alg=hmac-md5-96;ealg=null;spi-c=1;spi-s=2;port-c=5100;port-s=5102, " +
			"ipsec-3gpp;q=0.5;alg=hmac-sha-1-96;ealg=aes-cbc;spi-c=3;spi-s=4;port-c=5100;port-s=5102, " +
			"ipsec-3gpp;q=0.9;alg=foo;spi-c=5;spi-s=6;port-c=5100;port-s=5102, tls;q=1",
	})
	m, _, _, err := choose(server)
	if err != nil || m.spiC != 3 || !strings.Contains(m.raw, "aes-cbc") {
		t.Fatalf("chose %+v, %v", m, err)
	}
	if _, _, _, err := choose(parseMechanisms([]string{"ipsec-3gpp;alg=foo;spi-c=1;spi-s=2;port-c=1;port-s=2"})); err == nil {
		t.Fatal("unsupported algorithm chosen")
	}
}
