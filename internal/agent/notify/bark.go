package notify

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// KindBark names the Bark push channel.
// It is appended to Kinds to preserve the upstream positions, and the admin
// page lists it first (ui/src/components/NotifySettings.tsx).
const KindBark Kind = "bark"

// DefaultBarkServer is the public Bark server used when no server is set.
const DefaultBarkServer = "https://api.day.app"

// DefaultBarkCallSound is used for incoming calls when no sound was chosen.
const DefaultBarkCallSound = "multiwayinvitation"

// BarkSounds lists Bark's built-in sounds in picker order.
var BarkSounds = []string{
	"alarm", "anticipate", "bell", "birdsong", "bloom", "calypso", "chime", "choo",
	"descent", "electronic", "fanfare", "glass", "gotosleep", "healthnotification", "horn", "ladder",
	"mailsent", "minuet", "multiwayinvitation", "newmail", "newsflash", "noir", "paymentsuccess", "shake",
	"sherwoodforest", "silence", "spell", "suspense", "telegraph", "tiptoes", "typewriters", "update",
}

// ValidBarkSound also accepts the empty string to restore the event default.
func ValidBarkSound(sound string) bool { return sound == "" || slices.Contains(BarkSounds, sound) }

// CallSoundSystem rings incoming calls with the iPhone's own ringtone. Only
// the 号码托管 app can do that; Bark rings with DefaultBarkCallSound.
const CallSoundSystem = "system"

// ValidCallSound accepts the ringtones an incoming call can have.
func ValidCallSound(sound string) bool { return sound == CallSoundSystem || ValidBarkSound(sound) }

// WebhookKinds lists the channels that use group-bot webhook settings.
var WebhookKinds = []Kind{KindFeishu, KindDingTalk, KindWeCom}

// BarkConfig holds the destination and optional encryption settings for Bark.
type BarkConfig struct {
	// Enabled turns Bark notifications on.
	Enabled bool `json:"enabled"`
	// Server overrides DefaultBarkServer.
	Server string `json:"server"`
	// Link is the optional public address of the admin page.
	Link string `json:"link"`
	// OpenApp directs notification taps to the native app.
	OpenApp bool `json:"openApp"`
	// CallSound overrides DefaultBarkCallSound for ringing calls.
	CallSound string `json:"callSound"`
	// SMSSound leaves the sound up to Bark when empty.
	SMSSound string `json:"smsSound"`
	// Key identifies the receiving device.
	Key string `json:"-"`
	// Secret is the optional AES key configured in the Bark app.
	Secret string `json:"-"`
}

// Ready reports whether Bark notifications can be sent.
func (c BarkConfig) Ready() bool { return c.Enabled && c.Key != "" }

// EffectiveCallSound returns the sound Bark rings with, including older settings.
func (c BarkConfig) EffectiveCallSound() string {
	if c.CallSound == CallSoundSystem {
		return DefaultBarkCallSound
	}
	return cmp.Or(c.CallSound, DefaultBarkCallSound)
}

// CallSoundChoice is the ringtone the owner chose, CallSoundSystem included.
func (c BarkConfig) CallSoundChoice() string { return cmp.Or(c.CallSound, DefaultBarkCallSound) }

// Host returns the lower-case hostname of the effective push server, without its port.
func (c BarkConfig) Host() string {
	u, err := url.Parse(cmp.Or(c.Server, DefaultBarkServer))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

var barkDeviceKey = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// Validate checks the Bark settings before they are saved.
func (c BarkConfig) Validate() error {
	if c.Enabled && c.Key == "" {
		return errors.New("请填写 Bark 设备码")
	}
	if c.Key != "" && !barkDeviceKey.MatchString(c.Key) {
		return errors.New("设备码只能包含字母、数字、- 和 _")
	}
	if c.Server != "" && !validBarkURL(c.Server, true) {
		return errors.New("Bark 服务器地址须以 https:// 开头，包含主机名，且不能带账号密码、路径、查询串或 # 片段")
	}
	if c.Link != "" && !validBarkURL(c.Link, false) {
		return errors.New("管理页地址须以 https:// 开头，包含主机名，且不能带账号密码、查询串或 # 片段")
	}
	if !ValidCallSound(c.CallSound) {
		return errors.New("来电铃声无效，请选择 Bark 自带铃声")
	}
	if !ValidBarkSound(c.SMSSound) {
		return errors.New("短信铃声无效，请选择 Bark 自带铃声或 Bark 默认")
	}
	if c.Secret != "" {
		size := len(c.Secret)
		if (size != 16 && size != 24 && size != 32) || strings.IndexFunc(c.Secret, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
			return errors.New("加密密钥要 16、24 或 32 位字母数字，并和 Bark App「推送加密」里填的一致")
		}
	}
	return nil
}

func validBarkURL(raw string, server bool) bool {
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(raw, "https://") || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "#") || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	return !server || u.EscapedPath() == "" || u.EscapedPath() == "/"
}

// ParseBarkTarget extracts the server and device key from a Bark URL or bare key.
func ParseBarkTarget(input string) (server, key string, err error) {
	if !strings.Contains(input, "://") {
		return "", input, nil
	}
	u, err := url.Parse(strings.TrimSpace(input))
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return "", "", errors.New("Bark 地址格式不正确")
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(u.EscapedPath(), "/"), "/")
	if first == "" {
		return "", "", errors.New("地址里没有设备码")
	}
	// Parse has already validated the path's escapes.
	key, _ = url.PathUnescape(first)
	return u.Scheme + "://" + u.Host, key, nil
}

// Bark posts push notifications to a Bark server.
type Bark struct {
	// Client sends requests. A nil client uses the default 20 s timeout.
	Client *http.Client
}

func barkBody(n Note) string {
	var meta strings.Builder
	for _, span := range n.Meta {
		meta.WriteString(span.Text)
	}
	var fields []string
	for _, field := range n.Fields {
		fields = append(fields, field[0]+"："+field[1])
	}
	var parts []string
	for _, part := range []string{meta.String(), n.Headline, n.Body, strings.Join(fields, "\n"), n.Footnote} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return limitBarkText(strings.Join(parts, "\n\n"), 1200)
}

// limitBarkText keeps at most limit bytes of UTF-8 text before adding an ellipsis.
func limitBarkText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "…"
}

func barkPayload(cfg BarkConfig, n Note) (map[string]string, error) {
	app := map[string]string{"title": n.heading(), "body": barkBody(n)}
	if n.Code != "" {
		app["copy"] = n.Code
		app["autoCopy"] = "1"
	}
	fields := map[string]string{"group": "号码托管"}
	path := ""
	switch n.Event {
	case EventSMS:
		fields["group"], path = "短信", "messages"
		if cfg.SMSSound != "" {
			fields["sound"] = cfg.SMSSound
		}
	case EventRinging, EventMissed, EventSummary, EventAssistant:
		fields["group"], path = "来电", "calls"
	}
	if cfg.OpenApp {
		app["url"] = "phonehandoff://" + cmp.Or(path, "home")
	} else if cfg.Link != "" {
		link := cfg.Link
		if path != "" {
			var err error
			link, err = url.JoinPath(link, path)
			if err != nil {
				return nil, errors.New("管理页地址格式不正确")
			}
		}
		app["url"] = link
	}
	switch {
	case (n.Event == EventRinging || n.Event == EventOutage) && n.Quiet:
		fields["level"] = "passive"
	case n.Event == EventRinging:
		fields["call"] = "1"
		fields["sound"] = cfg.EffectiveCallSound()
		fields["level"] = "timeSensitive"
	case n.Event == EventAssistant || (n.Event == EventSummary && n.Urgent):
		fields["level"] = "timeSensitive"
	}
	if n.Ref != "" {
		fields["id"] = n.Ref
	}

	// Bark replaces userInfo with the decrypted JSON. Include all app fields
	// there while retaining the delivery options for the push server.
	maps.Copy(app, fields)
	if cfg.Secret == "" {
		app["device_key"] = cfg.Key
		return app, nil
	}
	var plain bytes.Buffer
	enc := json.NewEncoder(&plain)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(app); err != nil {
		return nil, err
	}
	iv, err := barkIV()
	if err != nil {
		return nil, err
	}
	fields["device_key"] = cfg.Key
	fields["iv"] = iv
	fields["ciphertext"], err = encryptBark(bytes.TrimSuffix(plain.Bytes(), []byte{'\n'}), cfg.Secret, iv)
	return fields, err
}

func barkIV() (string, error) {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	var iv [aes.BlockSize]byte
	limit := big.NewInt(int64(len(letters)))
	for i := range iv {
		index, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", errors.New("生成 Bark 加密 IV 失败")
		}
		iv[i] = letters[index.Int64()]
	}
	return string(iv[:]), nil
}

// encryptBark encrypts a JSON payload using the app's AES-CBC/PKCS7 format.
func encryptBark(plain []byte, secret, iv string) (string, error) {
	block, err := aes.NewCipher([]byte(secret))
	if err != nil {
		return "", errors.New("Bark 加密密钥长度不正确")
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	data := append(bytes.Clone(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, []byte(iv)).CryptBlocks(data, data)
	return base64.StdEncoding.EncodeToString(data), nil
}

// Send delivers a note to Bark, encrypting its contents when a secret is set.
func (b *Bark) Send(ctx context.Context, cfg BarkConfig, n Note) error {
	fields, err := barkPayload(cfg, n)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	endpoint, err := url.JoinPath(cmp.Or(cfg.Server, DefaultBarkServer), "push")
	if err != nil {
		return errors.New("Bark 服务器地址格式不正确")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return errors.New(cfg.scrub(err.Error()))
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	client := b.Client
	if client == nil {
		client = defaultBotClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("连接 Bark 失败：" + cfg.scrub(err.Error()))
	}
	defer resp.Body.Close()
	return barkReply(resp, cfg)
}

func barkReply(resp *http.Response, cfg BarkConfig) error {
	var reply struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	const maxReply = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	valid := err == nil && len(data) <= maxReply && json.Unmarshal(data, &reply) == nil
	if valid && resp.StatusCode == http.StatusOK && reply.Code == http.StatusOK {
		return nil
	}
	e := &botError{kind: KindBark, code: resp.StatusCode}
	if valid {
		e.text = limitBarkText(cfg.scrub(reply.Message), 200)
	}
	switch {
	case resp.StatusCode == http.StatusBadRequest || (valid && reply.Code == http.StatusBadRequest):
		e.code, e.permanent = http.StatusBadRequest, true
		text := "设备码无效或请求被拒绝，请到 Bark App 核对"
		if e.text != "" {
			text += "（" + e.text + "）"
		}
		e.text = text
	case resp.StatusCode == http.StatusNotFound:
		e.text, e.permanent = "Bark 服务器地址不对", true
	case resp.StatusCode == http.StatusTooManyRequests:
		e.limited = true
		e.text = cmp.Or(e.text, "发送太频繁，被 Bark 限流")
	default:
		if valid && reply.Code != 0 && reply.Code != resp.StatusCode {
			e.text = strings.TrimSpace("应答码 " + strconv.Itoa(reply.Code) + " " + e.text)
		}
		e.text = cmp.Or(e.text, "Bark 服务器应答异常")
	}
	e.text = cfg.scrub(e.text)
	return e
}

// scrub hides credentials in server messages and in URLs quoted by net/http.
func (c BarkConfig) scrub(text string) string {
	var clean strings.Builder
	start := 0
	for i := 0; i < len(text); {
		size := max(barkKeyPrefix(text[i:], c.Key), barkKeyPrefix(text[i:], c.Secret))
		if size == 0 {
			i++
			continue
		}
		clean.WriteString(text[start:i])
		clean.WriteString("•••")
		i += size
		start = i
	}
	clean.WriteString(text[start:])
	return clean.String()
}

// barkKeyPrefix counts the bytes occupied by a raw or URL-escaped key at
// the start of text. Query strings may use '+' for a space.
func barkKeyPrefix(text, key string) int {
	rawSize := 0
	if strings.HasPrefix(text, key) {
		rawSize = len(key)
	}
	pos := 0
	for i := 0; i < len(key); i++ {
		if pos == len(text) {
			return rawSize
		}
		if text[pos] == '%' && len(text)-pos >= 3 {
			value, err := strconv.ParseUint(text[pos+1:pos+3], 16, 8)
			if err == nil && byte(value) == key[i] {
				pos += 3
				continue
			}
		}
		if text[pos] != key[i] && !(text[pos] == '+' && key[i] == ' ') {
			return rawSize
		}
		pos++
	}
	return max(pos, rawSize)
}
