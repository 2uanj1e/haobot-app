package apns

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testTeam  = "TEAM123456"
	testKeyID = "KEY1234567"
	testToken = "0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"
)

func newTestKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

type request struct {
	proto  int
	path   string
	header http.Header
	body   string
}

// recorder is an HTTP/2 TLS stand-in for Apple's push server.
type recorder struct {
	mu       sync.Mutex
	requests []request
	status   int
	reason   string
	extra    http.Header
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	rec.mu.Lock()
	rec.requests = append(rec.requests, request{r.ProtoMajor, r.URL.Path, r.Header.Clone(), string(body)})
	status, reason, extra := rec.status, rec.reason, rec.extra
	rec.mu.Unlock()
	for k, v := range extra {
		w.Header()[k] = v
	}
	if status == 0 || status == http.StatusOK {
		w.Header().Set("apns-id", "00000000-0000-0000-0000-000000000001")
		return
	}
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"reason":%q}`, reason)
}

func (rec *recorder) respond(status int, reason string, extra http.Header) {
	rec.mu.Lock()
	rec.status, rec.reason, rec.extra = status, reason, extra
	rec.mu.Unlock()
}

func (rec *recorder) all() []request {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]request(nil), rec.requests...)
}

func newTestClient(t *testing.T) (*Client, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewUnstartedServer(rec)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return &Client{
		HTTP:  srv.Client(),
		Hosts: map[Env]string{Development: srv.URL + "/sandbox", Production: srv.URL},
	}, rec
}

func checkJWT(t *testing.T, authorization string, pub *ecdsa.PublicKey, iat int64) {
	t.Helper()
	token, ok := strings.CutPrefix(authorization, "bearer ")
	if !ok {
		t.Fatalf("authorization = %q, want a bearer token", authorization)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts", len(parts))
	}
	decode := func(part string, into any) {
		raw, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatal(err)
		}
	}
	var header, claims map[string]any
	decode(parts[0], &header)
	decode(parts[1], &claims)
	if want := map[string]any{"alg": "ES256", "kid": testKeyID}; !reflect.DeepEqual(header, want) {
		t.Errorf("token header = %v, want %v", header, want)
	}
	if want := map[string]any{"iss": testTeam, "iat": float64(iat)}; !reflect.DeepEqual(claims, want) {
		t.Errorf("token claims = %v, want %v", claims, want)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		t.Fatalf("signature is %d bytes (%v), want 64", len(sig), err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		t.Error("token signature does not verify with the key's public half")
	}
}

func TestSendRequest(t *testing.T) {
	key := newTestKey(t)
	cred := Credentials{TeamID: testTeam, KeyID: testKeyID, Key: key}
	now := time.Unix(1_800_000_000, 0)
	c, rec := newTestClient(t)
	c.Now = func() time.Time { return now }

	ring := Push{
		Token: testToken, Env: Development, Topic: "app.phonehandoff.ios.voip", VoIP: true,
		Priority: 10, Expiration: now.Add(20 * time.Second), Payload: []byte(`{"h":"c2VhbGVk"}`),
	}
	note := Push{
		Token: testToken, Env: Production, Topic: "app.phonehandoff.ios",
		Priority: 5, CollapseID: "call-42", Payload: []byte(`{"aps":{"mutable-content":1},"h":"eA=="}`),
	}
	for _, p := range []Push{ring, note} {
		if err := c.Send(context.Background(), cred, p); err != nil {
			t.Fatal(err)
		}
	}

	got := rec.all()
	if len(got) != 2 {
		t.Fatalf("server saw %d requests, want 2", len(got))
	}
	for i, tc := range []struct {
		path, pushType, topic, priority, expiration, collapse, body string
	}{
		{"/sandbox/3/device/" + testToken, "voip", "app.phonehandoff.ios.voip", "10",
			strconv.FormatInt(now.Unix()+20, 10), "", string(ring.Payload)},
		{"/3/device/" + testToken, "alert", "app.phonehandoff.ios", "5", "0", "call-42", string(note.Payload)},
	} {
		r := got[i]
		if r.proto != 2 {
			t.Errorf("request %d used HTTP/%d, want HTTP/2", i, r.proto)
		}
		if r.path != tc.path {
			t.Errorf("request %d path = %q, want %q", i, r.path, tc.path)
		}
		for name, want := range map[string]string{
			"apns-push-type": tc.pushType, "apns-topic": tc.topic, "apns-priority": tc.priority,
			"apns-expiration": tc.expiration, "content-type": "application/json",
		} {
			if v := r.header.Get(name); v != want {
				t.Errorf("request %d %s = %q, want %q", i, name, v, want)
			}
		}
		if v := r.header.Values("apns-collapse-id"); tc.collapse == "" && len(v) != 0 || tc.collapse != "" && (len(v) != 1 || v[0] != tc.collapse) {
			t.Errorf("request %d apns-collapse-id = %q, want %q", i, v, tc.collapse)
		}
		if r.body != tc.body {
			t.Errorf("request %d body = %q, want %q", i, r.body, tc.body)
		}
		checkJWT(t, r.header.Get("authorization"), &key.PublicKey, now.Unix())
	}
}

func TestTokenReused(t *testing.T) {
	key := newTestKey(t)
	cred := Credentials{TeamID: testTeam, KeyID: testKeyID, Key: key}
	now := time.Unix(1_800_000_000, 0)
	c, rec := newTestClient(t)
	c.Now = func() time.Time { return now }
	p := Push{Token: testToken, Env: Production, Topic: "app.phonehandoff.ios", Payload: []byte(`{}`)}
	send := func(cred Credentials) error { return c.Send(context.Background(), cred, p) }
	auth := func(i int) string { return rec.all()[i].header.Get("authorization") }

	for range 2 {
		if err := send(cred); err != nil {
			t.Fatal(err)
		}
	}
	if auth(0) != auth(1) {
		t.Fatal("a fresh token was signed for the second push; it should be reused")
	}

	now = now.Add(51 * time.Minute)
	if err := send(cred); err != nil {
		t.Fatal(err)
	}
	if auth(2) == auth(1) {
		t.Fatal("the token was reused after 51 minutes")
	}
	checkJWT(t, auth(2), &key.PublicKey, now.Unix())

	n := 3
	for _, reason := range []string{"InvalidProviderToken", "ExpiredProviderToken"} {
		rec.respond(http.StatusForbidden, reason, nil)
		if err := send(cred); err == nil {
			t.Fatalf("%s: Send returned nil", reason)
		}
		if auth(n) != auth(n-1) {
			t.Fatalf("%s: the rejected push did not use the cached token", reason)
		}
		rec.respond(http.StatusOK, "", nil)
		if err := send(cred); err != nil {
			t.Fatal(err)
		}
		if auth(n+1) == auth(n) {
			t.Fatalf("after %s the rejected token was used again", reason)
		}
		n += 2
	}

	other := Credentials{TeamID: testTeam, KeyID: "OTHERKEY12", Key: newTestKey(t)}
	if err := send(other); err != nil {
		t.Fatal(err)
	}
	if auth(n) == auth(n-1) {
		t.Fatal("a different key reused another key's token")
	}
}

func TestConcurrentSends(t *testing.T) {
	cred := Credentials{TeamID: testTeam, KeyID: testKeyID, Key: newTestKey(t)}
	c, rec := newTestClient(t)
	p := Push{Token: testToken, Env: Production, Topic: "app.phonehandoff.ios", Payload: []byte(`{}`)}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() { errs <- c.Send(context.Background(), cred, p) })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	tokens := map[string]bool{}
	for _, r := range rec.all() {
		tokens[r.header.Get("authorization")] = true
	}
	if len(tokens) != 1 {
		t.Fatalf("8 concurrent pushes used %d tokens, want 1", len(tokens))
	}
}

func TestErrors(t *testing.T) {
	cred := Credentials{TeamID: testTeam, KeyID: testKeyID, Key: newTestKey(t)}
	c, rec := newTestClient(t)
	p := Push{Token: testToken, Env: Production, Topic: "app.phonehandoff.ios", Payload: []byte(`{}`)}
	for _, tc := range []struct {
		status     int
		reason     string
		retryAfter string
		gone       bool
		retryable  bool
		wait       time.Duration
	}{
		{http.StatusGone, "Unregistered", "", true, false, 0},
		{http.StatusBadRequest, "BadDeviceToken", "", true, false, 0},
		{http.StatusBadRequest, "DeviceTokenNotForTopic", "", true, false, 0},
		{http.StatusBadRequest, "BadCollapseId", "", false, false, 0},
		{http.StatusForbidden, "InvalidProviderToken", "", false, false, 0},
		{http.StatusTooManyRequests, "TooManyRequests", "30", false, true, 30 * time.Second},
		{http.StatusInternalServerError, "InternalServerError", "", false, true, 0},
		{http.StatusServiceUnavailable, "ServiceUnavailable", "", false, true, 0},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			var extra http.Header
			if tc.retryAfter != "" {
				extra = http.Header{"Retry-After": {tc.retryAfter}}
			}
			rec.respond(tc.status, tc.reason, extra)
			err := c.Send(context.Background(), cred, p)
			if err == nil {
				t.Fatal("Send returned nil")
			}
			if errors.Is(err, ErrTokenGone) != tc.gone {
				t.Errorf("errors.Is(err, ErrTokenGone) = %v, want %v (%v)", !tc.gone, tc.gone, err)
			}
			var apnsErr *Error
			if !errors.As(err, &apnsErr) {
				t.Fatalf("err = %T %v, want *Error", err, err)
			}
			if apnsErr.Status != tc.status || apnsErr.Reason != tc.reason {
				t.Errorf("Error = %d %q, want %d %q", apnsErr.Status, apnsErr.Reason, tc.status, tc.reason)
			}
			if apnsErr.Retryable() != tc.retryable {
				t.Errorf("Retryable() = %v, want %v", apnsErr.Retryable(), tc.retryable)
			}
			if apnsErr.RetryAfter != tc.wait {
				t.Errorf("RetryAfter = %v, want %v", apnsErr.RetryAfter, tc.wait)
			}
			if !strings.Contains(err.Error(), tc.reason) {
				t.Errorf("message %q does not name the reason", err.Error())
			}
			if strings.Contains(err.Error(), testToken) {
				t.Errorf("message %q contains the phone's token", err.Error())
			}
		})
	}
}

// TestNetworkErrorHidesToken: the request URL carries the phone's token, so a
// connection failure must not repeat it into the logs.
func TestNetworkErrorHidesToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	closed := srv.URL
	srv.Close()
	c := &Client{Hosts: map[Env]string{Production: closed}}
	cred := Credentials{TeamID: testTeam, KeyID: testKeyID, Key: newTestKey(t)}
	err := c.Send(context.Background(), cred, Push{Token: testToken, Env: Production, Topic: "app.phonehandoff.ios"})
	if err == nil {
		t.Fatal("Send to a closed server returned nil")
	}
	if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), testToken[:16]) {
		t.Fatalf("error %q contains the phone's token", err)
	}
	var apnsErr *Error
	if errors.As(err, &apnsErr) {
		t.Fatalf("a connection failure came back as Apple's answer: %v", err)
	}
}

func TestSendRejectsBadInput(t *testing.T) {
	key := newTestKey(t)
	c, rec := newTestClient(t)
	good := Push{Token: testToken, Env: Production, Topic: "app.phonehandoff.ios", Payload: []byte(`{}`)}
	cred := Credentials{TeamID: testTeam, KeyID: testKeyID, Key: key}
	for name, tc := range map[string]struct {
		cred Credentials
		edit func(*Push)
	}{
		"no key":        {Credentials{TeamID: testTeam, KeyID: testKeyID}, func(*Push) {}},
		"empty token":   {cred, func(p *Push) { p.Token = "" }},
		"path in token": {cred, func(p *Push) { p.Token = "../../3/device/" + testToken }},
		"unknown env":   {cred, func(p *Push) { p.Env = "staging" }},
		"no topic":      {cred, func(p *Push) { p.Topic = "" }},
	} {
		p := good
		tc.edit(&p)
		if err := c.Send(context.Background(), tc.cred, p); err == nil {
			t.Errorf("%s: Send returned nil", name)
		}
	}
	if n := len(rec.all()); n != 0 {
		t.Fatalf("server saw %d requests for rejected pushes", n)
	}
}

func TestParseKey(t *testing.T) {
	key := newTestKey(t)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	good := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	parsed, err := ParseKey(good)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.Equal(key) {
		t.Fatal("ParseKey returned a different key")
	}

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaDER, _ := x509.MarshalPKCS8PrivateKey(rsaKey)
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p384DER, _ := x509.MarshalPKCS8PrivateKey(p384)
	secret := "SECRETCONTENTSHOULDNOTLEAK"
	for name, tc := range map[string]struct {
		input string
		want  string
	}{
		"not pem":     {"just some text " + secret, "读不出"},
		"broken pem":  {"-----BEGIN PRIVATE KEY-----\n" + base64.StdEncoding.EncodeToString([]byte(secret)) + "\n-----END PRIVATE KEY-----\n", "读不出"},
		"certificate": {string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte(secret)})), "读不出"},
		"rsa":         {string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaDER})), "这不是苹果推送密钥"},
		"p384":        {string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p384DER})), "这不是苹果推送密钥"},
	} {
		_, err := ParseKey([]byte(tc.input))
		if err == nil {
			t.Errorf("%s: ParseKey returned nil", name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q, want it to contain %q", name, err, tc.want)
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "PRIVATE") {
			t.Errorf("%s: error %q repeats the input", name, err)
		}
	}
}
