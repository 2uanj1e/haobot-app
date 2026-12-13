package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/f0rmatting/haobot/internal/agent/simmodem"
	"github.com/f0rmatting/haobot/internal/agent/transport"
)

func simArgs(t *testing.T, args ...string) *simFlags {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	f := registerSim(fs)
	for name, want := range map[string]string{"sim-devices": "1", "sim-control": "127.0.0.1:9082"} {
		if entry := fs.Lookup(name); entry == nil || entry.DefValue != want {
			t.Fatalf("flag -%s = %v, want default %q", name, entry, want)
		}
	}
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestSimStartRefusesPublicAddress checks that only a numeric loopback host is allowed.
func TestSimStartRefusesPublicAddress(t *testing.T) {
	previous := simmodem.Default
	defer func() { simmodem.Default = previous }()
	for _, addr := range []string{"0.0.0.0:9082", ":0", "[::]:0", "192.0.2.1:0", "localhost:0"} {
		f := simArgs(t, "-sim-control", addr)
		err := f.start(t.Context(), transport.KindSim, slog.New(slog.DiscardHandler))
		if err == nil || err.Error() != "-sim-control 只能监听本机地址（127.0.0.1 或 ::1）" {
			t.Fatalf("%q: got %v", addr, err)
		}
		if simmodem.Default != previous {
			t.Fatalf("%q: replaced the default hub", addr)
		}
	}
}

// TestSimStartDeviceRange checks both invalid boundaries before a hub or listener is created.
func TestSimStartDeviceRange(t *testing.T) {
	previous := simmodem.Default
	defer func() { simmodem.Default = previous }()
	for _, count := range []string{"0", "100"} {
		f := simArgs(t, "-sim-devices", count, "-sim-control", "127.0.0.1:0")
		err := f.start(t.Context(), transport.KindSim, slog.New(slog.DiscardHandler))
		const want = "-sim-devices 应在 1 至 99 之间"
		if err == nil || err.Error() != want {
			t.Fatalf("-sim-devices %s: got %v, want %q", count, err, want)
		}
		if simmodem.Default != previous {
			t.Fatalf("-sim-devices %s: replaced the default hub", count)
		}
	}
}

// TestSimStartTransportAndBind checks the non-sim no-op and synchronous bind errors.
func TestSimStartTransportAndBind(t *testing.T) {
	previous := simmodem.Default
	defer func() { simmodem.Default = previous }()
	log := slog.New(slog.DiscardHandler)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	f := simArgs(t, "-sim-control", addr)
	err = f.start(t.Context(), transport.KindSim, log)
	l.Close()
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("start on occupied port = %v, want address in use", err)
	}
	for _, kind := range []string{transport.KindUSB, transport.KindSerial} {
		if err := f.start(t.Context(), kind, log); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			conn.Close()
			t.Fatalf("%s started a control listener", kind)
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("%s: dial = %v, want connection refused", kind, err)
		}
	}
	if simmodem.Default != previous {
		t.Fatal("failed or non-sim start replaced the default hub")
	}
}

// TestSimStartLoopback checks the live control port, shared hub and cancellation on both IP families.
func TestSimStartLoopback(t *testing.T) {
	previous := simmodem.Default
	defer func() { simmodem.Default = previous }()
	for _, tc := range []struct {
		host string
		n    int
	}{{"127.0.0.1", 3}, {"::1", 99}} {
		t.Run(tc.host, func(t *testing.T) {
			if tc.host == "::1" {
				probe, err := net.Listen("tcp", "[::1]:0")
				if err != nil {
					t.Skipf("IPv6 loopback is unavailable: %v", err)
				}
				probe.Close()
			}
			var entry struct {
				// Addr is the bound address reported in the startup log.
				Addr string
			}
			// Wait for all server and client goroutines to exit after cancellation.
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var logs bytes.Buffer
				log := slog.New(slog.NewJSONHandler(&logs, nil))
				f := simArgs(t, "-sim-devices", strconv.Itoa(tc.n), "-sim-control", net.JoinHostPort(tc.host, "0"))
				if err := f.start(ctx, transport.KindSim, log); err != nil {
					t.Fatal(err)
				}
				if got := len(simmodem.Default.Names()); got != tc.n {
					t.Fatalf("default hub has %d devices, want %d", got, tc.n)
				}
				if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
					t.Fatal(err)
				}
				client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
				resp, err := client.Post("http://"+entry.Addr+"/devices/sim0/sms", "text/plain", strings.NewReader(`{"from":"10690000","text":"测试"}`))
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK || simmodem.Default.Device("sim0").Stored() != 1 {
					t.Fatalf("POST status %d, stored %d", resp.StatusCode, simmodem.Default.Device("sim0").Stored())
				}
			})
			l, err := net.Listen("tcp", entry.Addr)
			if err != nil {
				t.Fatalf("port still in use after cancellation: %v", err)
			}
			l.Close()
		})
	}
}
