package qmitest

import (
	"bytes"
	"encoding/binary"

	"github.com/damonto/wwan-go/qcom"
	"github.com/damonto/wwan-go/qcom/tlv"
	"github.com/damonto/wwan-go/sim/simfile"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
)

// Card is the SIM behind the port's UIM service: the application list and,
// unless ISIM is nil, an ISIM. Reads outside those files fail as on a card
// that lacks them.
type Card struct {
	ISIM *qmi.ISIM
	// Refuse, when set, fails every read of an ISIM file with this QMI
	// error, as a module does that cannot open the application.
	Refuse qcom.QMIError
	// Dir and IMPU are raw records put ahead of the other ones in EF_DIR
	// and the ISIM's EF_IMPU.
	Dir, IMPU [][]byte
	// MF, when set, is called when a file under the master file is read:
	// that leaves the master file selected on the card's basic channel. It
	// must not use the port.
	MF func()
}

// Application ids: the registered part and a made-up card issuer's tail.
var (
	usimAID = []byte{0xA0, 0x00, 0x00, 0x00, 0x87, 0x10, 0x02, 0xFF, 0x86, 0xFF, 0xFF, 0x89, 0xFF, 0xFF, 0xFF, 0xFF}
	isimAID = []byte{0xA0, 0x00, 0x00, 0x00, 0x87, 0x10, 0x04, 0xFF, 0x86, 0xFF, 0xFF, 0x89, 0xFF, 0xFF, 0xFF, 0xFF}
)

const (
	svcUIM = 0x0B

	uimReadTransparent = 0x0020
	uimReadRecord      = 0x0021
	uimFileAttributes  = 0x0024

	sessionPrimary         = 0 // primary GW provisioning: the USIM
	sessionNonProvisioning = 4 // non-provisioning, slot 1: the AID given
)

// SetCard puts a SIM behind the port. Without one the port has no UIM
// service.
func (p *Port) SetCard(c Card) {
	p.mu.Lock()
	p.card = &c
	p.mu.Unlock()
}

// cardFile is an elementary file: data, or records of one size.
type cardFile struct {
	data    []byte
	records [][]byte
}

// file finds the file a request's session and path TLVs name, or the QMI
// error reading it fails with.
func (c *Card) file(r Request) (cardFile, qcom.QMIError) {
	session, _ := r.TLV(0x01)
	path, _ := r.TLV(0x02)
	if len(session) < 2 || len(session) != 2+int(session[1]) || len(path) < 3 || len(path) != 3+int(path[2]) {
		return cardFile{}, qcom.QMIErrorMalformedMessage
	}
	id, aid := binary.LittleEndian.Uint16(path), session[2:]
	switch {
	case session[0] == sessionPrimary && len(aid) == 0 && id == 0x2F00 && bytes.Equal(path[3:], []byte{0x00, 0x3F}):
		if c.MF != nil {
			c.MF()
		}
		return cardFile{records: c.dir()}, 0
	case session[0] == sessionNonProvisioning && c.ISIM != nil && bytes.Equal(aid, isimAID) &&
		bytes.Equal(path[3:], []byte{0x00, 0x3F, 0xFF, 0x7F}):
		if c.Refuse != 0 {
			return cardFile{}, c.Refuse
		}
		switch id {
		case 0x6F02:
			return cardFile{data: textFile(c.ISIM.IMPI, 80)}, 0
		case 0x6F03:
			return cardFile{data: textFile(c.ISIM.Domain, 80)}, 0
		case 0x6F04:
			// One record more than filled, as cards have.
			records := padded(c.IMPU, 80)
			for _, s := range append(append([]string{}, c.ISIM.IMPUs...), "") {
				records = append(records, textFile(s, 80))
			}
			return cardFile{records: records}, 0
		}
	case c.Refuse != 0:
		return cardFile{}, c.Refuse
	}
	return cardFile{}, qcom.QMIErrorSIMFileNotFound
}

// dir is EF_DIR's records.
func (c *Card) dir() [][]byte {
	apps := []simfile.EFDirRecord{{AID: usimAID, Label: "USIM"}}
	if c.ISIM != nil {
		apps = append(apps, simfile.EFDirRecord{AID: isimAID, Label: "ISIM"})
	}
	out := padded(c.Dir, 48)
	for _, app := range apps {
		b, err := app.MarshalBinary()
		if err != nil {
			panic("qmitest: " + err.Error())
		}
		out = append(out, pad(b, 48))
	}
	return append(out, pad(nil, 48))
}

func padded(records [][]byte, size int) [][]byte {
	var out [][]byte
	for _, r := range records {
		out = append(out, pad(bytes.Clone(r), size))
	}
	return out
}

func pad(b []byte, size int) []byte {
	return append(b, bytes.Repeat([]byte{0xFF}, max(0, size-len(b)))...)
}

// textFile is an ISIM identity file: tag 80, length, value, then FF.
func textFile(s string, size int) []byte {
	if s == "" {
		return pad(nil, size)
	}
	return pad(append([]byte{0x80, byte(len(s))}, s...), size)
}

// answerUIM handles a UIM request; p.mu is held.
func (p *Port) answerUIM(r Request, reply func(uint16, ...tlv.TLV) []byte) []byte {
	f, code := p.card.file(r)
	if code != 0 {
		return reply(uint16(code))
	}
	ok := tlv.Bytes(0x10, []byte{0x90, 0x00}) // card result
	content := func(b []byte) tlv.TLV {
		return tlv.Bytes(0x11, append(binary.LittleEndian.AppendUint16(nil, uint16(len(b))), b...))
	}
	args, _ := r.TLV(0x03)
	switch r.ID {
	case uimFileAttributes:
		path, _ := r.TLV(0x02)
		a := qcom.RawFileAttributes{
			FileID: binary.LittleEndian.Uint16(path), FileSize: uint16(len(f.data)), FileType: qcom.QMIFileTypeTransparent,
		}
		if f.records != nil {
			a.FileType, a.RecordCount, a.RecordSize = qcom.QMIFileTypeLinearFixed, uint16(len(f.records)), uint16(len(f.records[0]))
			a.FileSize = a.RecordCount * a.RecordSize
		}
		b, err := a.MarshalBinary()
		if err != nil {
			return reply(errInternal)
		}
		return reply(0, ok, tlv.Bytes(0x11, b))
	case uimReadTransparent:
		if len(args) != 4 || f.records != nil {
			return reply(errInvalidArg)
		}
		from := int(binary.LittleEndian.Uint16(args))
		to := from + int(binary.LittleEndian.Uint16(args[2:]))
		if to > len(f.data) {
			return reply(errInvalidArg)
		}
		return reply(0, ok, content(f.data[from:to]))
	case uimReadRecord:
		if len(args) != 4 || f.records == nil {
			return reply(errInvalidArg)
		}
		n := int(binary.LittleEndian.Uint16(args))
		if n < 1 || n > len(f.records) || int(binary.LittleEndian.Uint16(args[2:])) != len(f.records[n-1]) {
			return reply(errInvalidArg)
		}
		return reply(0, ok, content(f.records[n-1]))
	}
	return reply(errInvalidQMI)
}
