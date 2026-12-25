//go:build !cgo

package transport

import (
	"fmt"
	"io"

	"github.com/f0rmatting/haobot/internal/agent/qmi"
)

func openUSBQMI(_ io.ReadWriteCloser, iface int) (qmi.Link, error) {
	return nil, fmt.Errorf("%d 号口：主机通话的数据口要用带 libusb 的 cgo 版本", iface)
}
