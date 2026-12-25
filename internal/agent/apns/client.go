// Package apns sends pushes to Apple's push service over HTTP/2. Requests are
// signed with the owner's .p8 key (token-based authentication), so the same
// key serves the app's notifications and its incoming-call pushes.
package apns

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Env is the push environment a phone registered in: development for builds
// signed by Xcode, production for TestFlight and App Store builds.
type Env string

const (
	Development Env = "development"
	Production  Env = "production"
)

var appleHosts = map[Env]string{
	Development: "https://api.sandbox.push.apple.com",
	Production:  "https://api.push.apple.com",
}

// Apple rejects tokens older than an hour and refreshes more often than every
// 20 minutes, so one token serves 50 minutes.
const tokenLifetime = 50 * time.Minute

// Credentials is the owner's push key and the IDs Apple shows next to it.
type Credentials struct {
	TeamID, KeyID string
	Key           *ecdsa.PrivateKey
}

// ParseKey reads the .p8 file Apple hands out: a PKCS#8 P-256 private key.
// Errors never repeat the input.
func ParseKey(pemText []byte) (*ecdsa.PrivateKey, error) {
	unreadable := errors.New("读不出推送密钥，请选择从苹果开发者网站下载的 .p8 文件")
	block, _ := pem.Decode(pemText)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, unreadable
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, unreadable
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("这不是苹果推送密钥：苹果推送密钥是 P-256 的 .p8 文件")
	}
	return key, nil
}

// Push is one request to Apple.
type Push struct {
	Token      string    // the phone's push token, in hex
	Env        Env       // which Apple server the token belongs to
	Topic      string    // the app's bundle ID; callers add ".voip" for incoming-call pushes
	VoIP       bool      // apns-push-type voip instead of alert
	Priority   int       // 10 or 5; 0 leaves Apple's default
	Expiration time.Time // the zero time means deliver now or never
	CollapseID string    // replaces an earlier notification with the same ID
	Payload    []byte
}

// Client sends pushes. Its zero value talks to Apple; tests replace the fields.
type Client struct {
	HTTP  *http.Client     // nil: an HTTP/2 client with a 10-second timeout
	Hosts map[Env]string   // nil: Apple's two servers
	Now   func() time.Time // nil: time.Now

	once   sync.Once
	client *http.Client
	mu     sync.Mutex
	tokens map[tokenID]signedToken
}

type tokenID struct{ team, kid, key string }

type signedToken struct {
	value  string
	issued time.Time
}

// ErrTokenGone means Apple no longer accepts this phone's push token: the app
// was deleted, reinstalled or moved to another environment. Stop using it.
var ErrTokenGone = errors.New("这台手机的推送登记已失效")

// Error is Apple's answer to a push it did not accept.
type Error struct {
	Status     int
	Reason     string // Apple's reason, such as BadDeviceToken
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	reason := e.Reason
	if reason == "" {
		reason = "HTTP " + strconv.Itoa(e.Status)
	}
	switch {
	case e.gone():
		return fmt.Sprintf("%s（%s）", ErrTokenGone, reason)
	case e.Retryable():
		return fmt.Sprintf("苹果推送服务器暂时不可用（%s）", reason)
	default:
		return fmt.Sprintf("苹果推送拒绝了请求（%s）", reason)
	}
}

// Retryable reports whether the same push may succeed later.
func (e *Error) Retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}

// Is makes errors.Is(err, ErrTokenGone) true for answers that retire a token.
func (e *Error) Is(target error) bool { return target == ErrTokenGone && e.gone() }

func (e *Error) gone() bool {
	switch e.Status {
	case http.StatusGone:
		return true
	case http.StatusBadRequest:
		return e.Reason == "BadDeviceToken" || e.Reason == "DeviceTokenNotForTopic"
	}
	return false
}

// Send delivers one push. Network failures come back as plain errors without
// the request URL, which holds the phone's token.
func (c *Client) Send(ctx context.Context, cred Credentials, p Push) error {
	if cred.Key == nil || cred.TeamID == "" || cred.KeyID == "" {
		return errors.New("还没设置苹果推送密钥")
	}
	if !validToken(p.Token) {
		return errors.New("这台手机的推送登记格式不对")
	}
	if p.Topic == "" {
		return errors.New("推送缺少 App 标识")
	}
	hosts := c.Hosts
	if hosts == nil {
		hosts = appleHosts
	}
	host, ok := hosts[p.Env]
	if !ok {
		return fmt.Errorf("不认识的推送环境 %q", p.Env)
	}
	token, err := c.token(cred)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+p.Token, bytes.NewReader(p.Payload))
	if err != nil {
		return err
	}
	pushType := "alert"
	if p.VoIP {
		pushType = "voip"
	}
	expiration := "0"
	if !p.Expiration.IsZero() {
		expiration = strconv.FormatInt(p.Expiration.Unix(), 10)
	}
	req.Header.Set("authorization", "bearer "+token)
	req.Header.Set("apns-push-type", pushType)
	req.Header.Set("apns-topic", p.Topic)
	req.Header.Set("apns-expiration", expiration)
	req.Header.Set("content-type", "application/json")
	if p.Priority != 0 {
		req.Header.Set("apns-priority", strconv.Itoa(p.Priority))
	}
	if p.CollapseID != "" {
		req.Header.Set("apns-collapse-id", p.CollapseID)
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("连不上苹果推送服务器：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body)
	apnsErr := &Error{Status: resp.StatusCode, Reason: body.Reason}
	if seconds, err := strconv.Atoi(resp.Header.Get("retry-after")); err == nil && seconds > 0 {
		apnsErr.RetryAfter = time.Duration(seconds) * time.Second
	}
	if resp.StatusCode == http.StatusForbidden && (body.Reason == "InvalidProviderToken" || body.Reason == "ExpiredProviderToken") {
		c.forget(cred, token)
	}
	return apnsErr
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	c.once.Do(func() {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.ForceAttemptHTTP2 = true
		c.client = &http.Client{Transport: transport, Timeout: 10 * time.Second}
	})
	return c.client
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// token returns a signed provider token, reusing one while it is fresh. Keys
// are told apart by their public half, so reloading the same key from
// settings does not re-sign (Apple refuses refreshes more than every 20 min).
func (c *Client) token(cred Credentials) (string, error) {
	id, err := identify(cred)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now() // under the lock, or a token signed meanwhile looks to be from the future
	if t, ok := c.tokens[id]; ok && !now.Before(t.issued) && now.Sub(t.issued) < tokenLifetime {
		return t.value, nil
	}
	value, err := sign(cred, now)
	if err != nil {
		return "", err
	}
	if c.tokens == nil {
		c.tokens = map[tokenID]signedToken{}
	}
	c.tokens[id] = signedToken{value, now}
	return value, nil
}

func (c *Client) forget(cred Credentials, value string) {
	id, err := identify(cred)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tokens[id].value == value {
		delete(c.tokens, id)
	}
}

func identify(cred Credentials) (tokenID, error) {
	pub, err := cred.Key.PublicKey.ECDH()
	if err != nil {
		return tokenID{}, errors.New("这不是苹果推送密钥：苹果推送密钥是 P-256 的 .p8 文件")
	}
	return tokenID{cred.TeamID, cred.KeyID, string(pub.Bytes())}, nil
}

// sign makes the ES256 JWT Apple expects: header {alg, kid}, claims {iss, iat},
// and a raw 64-byte r‖s signature.
func sign(cred Credentials, now time.Time) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "ES256", "kid": cred.KeyID})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{cred.TeamID, now.Unix()})
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	unsigned := encode(header) + "." + encode(claims)
	digest := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, cred.Key, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return unsigned + "." + encode(sig), nil
}

func validToken(token string) bool {
	if token == "" || len(token) > 200 {
		return false
	}
	for _, ch := range token {
		if !('0' <= ch && ch <= '9' || 'a' <= ch && ch <= 'f' || 'A' <= ch && ch <= 'F') {
			return false
		}
	}
	return true
}
