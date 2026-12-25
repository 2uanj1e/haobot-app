package qmi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/damonto/wwan-go/qcom"
	wwanqmi "github.com/damonto/wwan-go/qcom/qmi"
	"github.com/damonto/wwan-go/sim"
	"github.com/damonto/wwan-go/sim/card"
	"github.com/damonto/wwan-go/sim/command"
	"github.com/damonto/wwan-go/sim/simfile"
)

// ISIM is what the SIM's ISIM application says about the subscriber
// (TS 31.103). A blank file leaves its field empty.
type ISIM struct {
	IMPI   string   // private identity, EF_IMPI
	Domain string   // home network domain, EF_DOMAIN
	IMPUs  []string // public identities, the filled records of EF_IMPU in order

	Skipped int // filled records of EF_IMPU that make no sense

	// Unreleased is why the module may still hold a client id of the
	// reading, or nil. What was read is good all the same.
	Unreleased error
}

// ErrNoISIM means the SIM lists its applications and has no ISIM.
var ErrNoISIM = errors.New("SIM 卡没有 ISIM")

var (
	isimAID  = []byte{0xA0, 0x00, 0x00, 0x00, 0x87, 0x10, 0x04} // TS 101 220 annex E
	efDir    = []byte{0x2F, 0x00}
	efIMPI   = []byte{0x6F, 0x02}
	efDomain = []byte{0x6F, 0x03}
	efIMPU   = []byte{0x6F, 0x04}
)

// ReadISIM reads the SIM's ISIM over the port's UIM service. It only reads,
// but the list of applications lies outside the USIM, so after it the USIM
// is no longer the selected directory on the channel AT+CSIM uses:
// modem.AuthenticateUSIM sees to that. Like Ping it takes over ReadControl:
// call it before StartData. Its errors carry no identities.
func ReadISIM(ctx context.Context, l Link) (id ISIM, err error) {
	client, err := qcom.NewClient(wwanqmi.New(newLinkConn(l)))
	if err != nil {
		return ISIM{}, err
	}
	defer func() {
		// Close has nothing to say after the port failed, or the module left
		// Get Client ID unanswered, though it may have given one out.
		id.Unreleased = client.Close()
		if lost := new(wwanqmi.TransportError); id.Unreleased == nil && errors.As(err, &lost) {
			id.Unreleased = lost
		}
	}()
	reader, err := sim.NewQCOM(client)
	if err != nil {
		return ISIM{}, err
	}
	aid, err := findISIM(ctx, reader)
	if err != nil {
		return ISIM{}, err
	}

	app := command.App{Reader: isimReader{reader, client}, AID: aid}
	one := func(name string, file []byte) (string, error) {
		raw, err := app.Transparent(ctx, file)
		if err != nil {
			return "", fmt.Errorf("读不到 ISIM 的%s：%w", name, err)
		}
		s, ok := simText(raw)
		if !ok {
			return "", fmt.Errorf("ISIM 的%s看不懂", name)
		}
		return s, nil
	}
	if id.IMPI, err = one("私有身份", efIMPI); err != nil {
		return ISIM{}, err
	}
	if id.Domain, err = one("归属域", efDomain); err != nil {
		return ISIM{}, err
	}
	records, err := app.LinearFixed(ctx, efIMPU)
	if err != nil {
		return ISIM{}, fmt.Errorf("读不到 ISIM 的公有身份：%w", err)
	}
	for _, raw := range records {
		switch s, ok := simText(raw); {
		case !ok:
			id.Skipped++ // a spare record left half written spoils no other
		case s != "":
			id.IMPUs = append(id.IMPUs, s)
		}
	}
	if len(id.IMPUs) == 0 && id.Skipped > 0 {
		return ISIM{}, errors.New("ISIM 的公有身份看不懂")
	}
	return id, nil
}

// findISIM finds the ISIM's full AID in EF_DIR, the card's list of
// applications. It looks for the AID itself rather than parse the records:
// the library's list gives up at the first record written in a way it does
// not know.
func findISIM(ctx context.Context, r card.Reader) ([]byte, error) {
	dir := card.FileRef{Path: efDir}
	fail := func(err error) ([]byte, error) { return nil, fmt.Errorf("读不到 SIM 卡的应用列表：%w", err) }
	a, err := r.FileAttributes(ctx, dir)
	if err != nil {
		return fail(err)
	}
	if a.FileStructure != simfile.StructureLinearFixed {
		return fail(errors.New("文件结构不对"))
	}
	apps := 0
	for n := uint16(1); n <= a.RecordCount; n++ {
		rec, err := r.ReadRecord(ctx, card.RecordRead{File: dir, Record: n, Length: a.RecordSize})
		if err != nil {
			return fail(err)
		}
		if blank(rec) {
			continue
		}
		apps++
		i := bytes.Index(rec, isimAID)
		if i < 0 {
			continue
		}
		// Tag 4F, length, AID (TS 102 221 13.1).
		if i < 2 || rec[i-2] != 0x4F || int(rec[i-1]) < len(isimAID) || i+int(rec[i-1]) > len(rec) {
			return fail(errors.New("ISIM 那一条看不懂"))
		}
		return bytes.Clone(rec[i : i+int(rec[i-1])]), nil
	}
	if apps == 0 {
		return fail(errors.New("是空的")) // there is a USIM at least, so this proves nothing
	}
	return nil, fmt.Errorf("%w（应用列表里有 %d 个别的应用）", ErrNoISIM, apps)
}

// isimReader reads an application's files in the non-provisioning session
// with its full AID and in no other. The library's reader goes on to the
// card session, without an AID, after an access error: that could name
// another application's file, and it hides the first error, which tells a
// locked ISIM from a module that cannot open one.
type isimReader struct {
	card.Reader
	client *qcom.Client
}

func (r isimReader) file(f card.FileRef) qcom.File {
	return qcom.File{
		Session: qcom.SessionNonProvisioningSlot1, AID: f.AID,
		Path: append([]byte{0x3F, 0x00, 0x7F, 0xFF}, f.Path...),
	}
}

func (r isimReader) FileAttributes(ctx context.Context, f card.FileRef) (card.FileAttributes, error) {
	a, err := r.client.FileAttributes(ctx, r.file(f))
	return card.FileAttributes{
		FileStructure: simfile.FileStructure(a.FileStructure), FileType: simfile.FileType(a.FileType),
		RecordSize: a.RecordSize, RecordCount: a.RecordCount, FileSize: a.FileSize,
	}, err
}

func (r isimReader) ReadTransparent(ctx context.Context, req card.TransparentRead) ([]byte, error) {
	return r.client.ReadTransparent(ctx, qcom.TransparentRead{File: r.file(req.File), Offset: req.Offset, Length: req.Length})
}

func (r isimReader) ReadRecord(ctx context.Context, req card.RecordRead) ([]byte, error) {
	return r.client.ReadRecord(ctx, qcom.RecordRead{File: r.file(req.File), Record: req.Record, Length: req.Length})
}

// blank reports whether nothing was written to a file or record.
func blank(raw []byte) bool {
	return !slices.ContainsFunc(raw, func(b byte) bool { return b != 0xFF && b != 0x00 })
}

// simText decodes an identity file: a TLV with tag 80, padded with FF. A
// file never written, all FF or with an empty value, gives "".
func simText(raw []byte) (string, bool) {
	if blank(raw) || (len(raw) >= 2 && raw[0] == 0x80 && raw[1] == 0) {
		return "", true
	}
	var t simfile.Text
	if err := t.UnmarshalBinary(raw); err != nil {
		return "", false // the error may quote the file
	}
	return t.String(), true
}
