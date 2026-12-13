package web

import (
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"os"
	"sync"
	"time"
)

// ReloadingCertificate loads a file-backed key pair and returns a TLS
// GetCertificate callback that checks for renewal at most once a minute.
func ReloadingCertificate(certPath, keyPath string, log *slog.Logger) (func(*tls.ClientHelloInfo) (*tls.Certificate, error), error) {
	return newCertificateReloader(certPath, keyPath, log, time.Minute, time.Now)
}

type certificateFileStamp struct {
	modTime time.Time
	size    int64
}

type certificateReloader struct {
	certPath, keyPath string
	log               *slog.Logger
	interval          time.Duration
	now               func() time.Time

	mu        sync.Mutex
	nextCheck time.Time
	current   *tls.Certificate
	loaded    [2]certificateFileStamp
	lastError string
}

func newCertificateReloader(certPath, keyPath string, log *slog.Logger, interval time.Duration, now func() time.Time) (func(*tls.ClientHelloInfo) (*tls.Certificate, error), error) {
	r := &certificateReloader{certPath: certPath, keyPath: keyPath, log: log, interval: interval, now: now}
	if err := r.refresh(); err != nil {
		return nil, err
	}
	r.nextCheck = now().Add(interval)
	return r.getCertificate, nil
}

func (r *certificateReloader) getCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := r.now(); !now.Before(r.nextCheck) {
		r.nextCheck = now.Add(r.interval)
		if err := r.refresh(); err != nil {
			if msg := err.Error(); msg != r.lastError {
				r.log.Warn("could not reload TLS certificate, serving previous certificate", "error", err)
				r.lastError = msg
			}
		} else {
			r.lastError = ""
		}
	}
	return r.current, nil
}

func (r *certificateReloader) refresh() error {
	var stamps [2]certificateFileStamp
	for i, path := range []string{r.certPath, r.keyPath} {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		stamps[i] = certificateFileStamp{modTime: info.ModTime(), size: info.Size()}
	}
	if r.current != nil && stamps == r.loaded && r.lastError == "" {
		return nil
	}
	cert, err := tls.LoadX509KeyPair(r.certPath, r.keyPath)
	if err != nil {
		return err
	}
	if cert.Leaf == nil { // GODEBUG=x509keypairleaf=0
		cert.Leaf, err = x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return err
		}
	}
	r.current = &cert
	r.loaded = stamps
	r.log.Info("loaded TLS certificate", "expires", cert.Leaf.NotAfter)
	return nil
}
