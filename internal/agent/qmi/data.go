package qmi

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/damonto/wwan-go/qcom"
	wwanqmi "github.com/damonto/wwan-go/qcom/qmi"
)

// DataSession is one running data connection.
type DataSession struct {
	Addr    netip.Prefix
	Gateway netip.Addr
	MTU     int
	// PCSCF is the IPv6 P-CSCF addresses the module reported for the
	// connection; PCSCFErr says why they could not be read. The host
	// still takes the P-CSCF from AT+CGCONTRDP; this is the cross-check.
	PCSCF    []netip.Addr
	PCSCFErr error

	client   *qcom.Client
	pdn      *qcom.PDNSession
	unwatch  context.CancelFunc
	stopping atomic.Bool

	downOnce, stopOnce sync.Once
	down, stopped      chan struct{}
	stopErr            error
}

// IMSProfile is the module's profile (context id) of the ims connection.
const IMSProfile uint8 = 5

// StartData switches the port to raw IP and brings up an IPv6 connection on
// apn, on the module's profile number profile (0 lets the module choose: it
// then takes profile 1 as the template). Stop leaves the link open, so a
// new session can start on it.
//
// A module that never answers makes StartData return about 10 s after it
// began even when ctx ends sooner: wwan-go settles a client-id request it
// has sent, so the module is not left holding an id nobody releases.
func StartData(ctx context.Context, l Link, apn string, profile uint8) (*DataSession, error) {
	conn := newLinkConn(l)
	tr := wwanqmi.New(conn)
	client, err := qcom.NewClient(tr)
	if err != nil {
		return nil, err
	}
	raw, off := qcom.WDALinkLayerRawIP, qcom.WDAAggregationDisabled
	format, err := client.SetWDADataFormat(ctx, qcom.WDADataFormatConfig{
		LinkLayerProtocol: &raw, UplinkAggregation: &off, DownlinkAggregation: &off,
	})
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("模块不接受 raw-IP 数据格式：%w", err)
	}
	if format.LinkLayerProtocolKnown && format.LinkLayerProtocol != raw {
		client.Close()
		return nil, errors.New("模块没有切到 raw-IP 数据格式")
	}

	pdn, err := client.OpenPDN(ctx, qcom.PDNConfig{APN: apn, IPPreference: qcom.WDSIPPreferenceIPv6, ProfileIndex: profile})
	if err != nil {
		client.Close()
		var refused *qcom.WDSStartNetworkError
		if errors.As(err, &refused) && refused.HasCallEndReason {
			return nil, fmt.Errorf("模块拉不起 %s 连接（结束原因 %d）：%w", apn, uint16(refused.CallEndReason), err)
		}
		return nil, fmt.Errorf("模块拉不起 %s 连接：%w", apn, err)
	}
	s := &DataSession{client: client, pdn: pdn, MTU: 1500, down: make(chan struct{}), stopped: make(chan struct{})}
	info := pdn.Info()
	addr, ok := netip.AddrFromSlice(info.LocalIPv6)
	if !ok || !addr.Is6() || addr.Is4In6() {
		s.close()
		return nil, errors.New("模块没有给出 IPv6 地址")
	}
	s.Addr = netip.PrefixFrom(addr, int(info.IPv6PrefixLength))
	if gw, ok := netip.AddrFromSlice(info.IPv6Gateway); ok {
		s.Gateway = gw
	}
	if info.MTU > 0 {
		s.MTU = int(info.MTU)
	}

	s.PCSCF, s.PCSCFErr = readPCSCF(ctx, tr, conn)

	watchCtx, unwatch := context.WithCancel(context.WithoutCancel(ctx))
	s.unwatch = unwatch
	events, err := pdn.WatchStatus(watchCtx)
	if err != nil {
		s.close()
		return nil, fmt.Errorf("订阅不到数据连接的状态：%w", err)
	}
	go s.watch(events)
	return s, nil
}

// readPCSCF asks for the connection's P-CSCF addresses, which wwan-go's
// OpenPDN does not request, on the WDS client that started it.
func readPCSCF(ctx context.Context, tr *wwanqmi.Transport, conn *linkConn) ([]netip.Addr, error) {
	cid, ok := conn.startClient()
	if !ok {
		return nil, errors.New("没看到开连接的 WDS 客户端")
	}
	ctx, cancel := context.WithTimeout(ctx, pcscfTimeout)
	defer cancel()
	resp, err := tr.Do(ctx, qcom.WDSGetRuntimeSettingsRequest{
		ClientID: cid, TransactionID: pcscfTxn, Timeout: pcscfTimeout,
		RequestedSettings: qcom.WDSRuntimeMaskPCSCFServer | qcom.WDSRuntimeMaskPCSCFUsingPCO,
	}.Request())
	if err == nil {
		err = qcom.ResultError(resp.TLVs)
	}
	if err != nil {
		return nil, fmt.Errorf("读不到 P-CSCF：%w", err)
	}
	var parsed qcom.WDSGetRuntimeSettingsResponse
	if err := parsed.UnmarshalTLVs(resp.TLVs); err != nil {
		return nil, fmt.Errorf("看不懂 P-CSCF：%w", err)
	}
	var out []netip.Addr
	for _, ip := range parsed.Settings.PCSCFIPs {
		if a, ok := netip.AddrFromSlice(ip); ok && a.Is6() && !a.Is4In6() {
			out = append(out, a)
		}
	}
	return out, nil
}

const (
	pcscfTimeout = 5 * time.Second
	// pcscfTxn is far above the ids wwan-go's client hands out: it counts
	// up from 1 and a connection takes a dozen or so.
	pcscfTxn = 0xFF00
)

// watch closes Down when the module reports the connection gone or the
// port stops answering.
func (s *DataSession) watch(events <-chan qcom.WDSPacketServiceEvent) {
	for ev := range events {
		if ev.Status.ConnectionStatus == qcom.WDSConnectionStatusDisconnected {
			break
		}
	}
	if !s.stopping.Load() {
		s.downOnce.Do(func() { close(s.down) })
	}
}

// Down is closed when the module reports the connection disconnected.
func (s *DataSession) Down() <-chan struct{} { return s.down }

// Stop ends the connection and gives the client ids back. It waits for the
// module at most until ctx ends.
func (s *DataSession) Stop(ctx context.Context) error {
	s.stopOnce.Do(func() {
		s.stopping.Store(true)
		go func() {
			s.stopErr = s.close()
			close(s.stopped)
		}()
	})
	select {
	case <-s.stopped:
		return s.stopErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *DataSession) close() error {
	if s.unwatch != nil {
		s.unwatch()
	}
	return errors.Join(s.pdn.Close(), s.client.Close())
}
