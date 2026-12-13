package web

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestCertificateReloaderHandshake(t *testing.T) {
	const name = "home.example"
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }
	roots := x509.NewCertPool()
	makePair := func(notAfter time.Time) ([]byte, []byte, *x509.Certificate) {
		t.Helper()
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(notAfter.Unix()), DNSNames: []string{name},
			NotBefore: now.Add(-time.Hour), NotAfter: notAfter,
		}
		der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			t.Fatal(err)
		}
		roots.AddCert(leaf)
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), leaf
	}
	certA, keyA, leafA := makePair(now.Add(24 * time.Hour))
	certB, keyB, leafB := makePair(now.Add(48 * time.Hour))

	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "fullchain.cer"), filepath.Join(dir, "home.key")
	write := func(path string, data []byte, mtime time.Time) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	write(certPath, certA, now)
	write(keyPath, keyA, now)

	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, nil))
	const interval = time.Minute
	getCert, err := newCertificateReloader(certPath, keyPath, log, interval, clock)
	if err != nil {
		t.Fatal(err)
	}
	server := &tls.Config{GetCertificate: getCert}
	client := &tls.Config{ServerName: name, RootCAs: roots, Time: clock}
	check := func(want *x509.Certificate, count int) {
		t.Helper()
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range count {
			wg.Go(func() {
				<-start
				got, err := handshakeLeaf(client, server)
				if err != nil {
					t.Errorf("TLS handshake: %v", err)
				} else if !got.Equal(want) {
					t.Errorf("peer certificate serial = %v, want %v", got.SerialNumber, want.SerialNumber)
				}
			})
		}
		close(start)
		wg.Wait()
	}
	check(leafA, 1)

	// Preserve both mtimes. A size change alone must trigger one reload.
	write(certPath, append(certB, bytes.Repeat([]byte("\n"), len(certA))...), now)
	write(keyPath, keyB, now)
	now = now.Add(interval / 2)
	check(leafA, 1)
	now = now.Add(interval)
	check(leafB, 16)

	// acme.sh has replaced only the key. The previous pair must still work.
	write(keyPath, keyA, now)
	now = now.Add(2 * interval)
	check(leafB, 8)
	now = now.Add(2 * interval)
	check(leafB, 2)

	// A missing file followed by a partial write also keeps serving B.
	if err := os.Remove(certPath); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * interval)
	check(leafB, 1)
	write(certPath, bytes.Repeat([]byte("?"), len(certA)), now)
	partialMtime := now
	now = now.Add(2 * interval)
	check(leafB, 1)

	// Finish the write with the same size and mtime as the failed attempt.
	write(certPath, certA, partialMtime)
	now = now.Add(2 * interval)
	check(leafA, 8)
	now = now.Add(2 * interval)
	check(leafA, 1)

	wantExpiry := []time.Time{leafA.NotAfter, leafB.NotAfter, leafA.NotAfter}
	infos, warns := 0, 0
	for _, line := range bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n")) {
		var record struct {
			Level   string
			Expires time.Time
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		switch record.Level {
		case "INFO":
			if infos >= len(wantExpiry) || !record.Expires.Equal(wantExpiry[infos]) {
				t.Errorf("unexpected expiry at INFO record %d: %v", infos+1, record.Expires)
			}
			infos++
		case "WARN":
			warns++
		}
	}
	if infos != len(wantExpiry) || warns != 3 {
		t.Errorf("got %d info and %d warn records, want 3 successful loads and 3 distinct errors:\n%s", infos, warns, &logs)
	}
}

func handshakeLeaf(clientConfig, serverConfig *tls.Config) (*x509.Certificate, error) {
	clientConn, serverConn := net.Pipe()
	done := make(chan error, 1)
	go func() {
		defer serverConn.Close()
		done <- tls.Server(serverConn, serverConfig).Handshake()
	}()
	client := tls.Client(clientConn, clientConfig)
	err := client.Handshake()
	clientConn.Close()
	serverErr := <-done
	if err != nil {
		return nil, err
	}
	if serverErr != nil {
		return nil, serverErr
	}
	return client.ConnectionState().PeerCertificates[0], nil
}
