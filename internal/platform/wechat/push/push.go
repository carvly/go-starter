// Package push 是微信小程序消息推送（开发者服务器接收）的协议层：GET 校验、安全模式下的验签解密、应答加密签名。只支持
// 安全模式 + JSON：明文模式的包体没有签名保护，XML 不用。不认识具体事件，事件的含义由调用方解析解密后的明文。
// 官方说明见 https://developers.weixin.qq.com/miniprogram/dev/framework/server-ability/message-push.html。
package push

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// ErrInvalid 是推送不合法：签名不对、不是安全模式、包体不是 JSON、解密失败或 AppID 不是本小程序。
var ErrInvalid = errors.New("push: invalid message")

// Config 是小程序后台「消息推送配置」里的三项和本小程序的 AppID。
type Config struct {
	AppID string
	Token string
	// EncodingAESKey 是 43 个字符的消息加解密密钥。
	EncodingAESKey string
}

// Codec 校验、解密推送，加密应答。
type Codec struct {
	appID string
	token string
	key   []byte
	// random 为 nil 时用 crypto/rand，测试用它固定应答里的 16 字节随机串。
	random io.Reader
}

// New 校验配置并构造 Codec。
func New(cfg Config) (*Codec, error) {
	if cfg.AppID == "" || cfg.Token == "" {
		return nil, errors.New("push: app id and token are required")
	}
	if len(cfg.EncodingAESKey) != 43 {
		return nil, errors.New("push: EncodingAESKey must be 43 characters")
	}
	key, err := base64.StdEncoding.DecodeString(cfg.EncodingAESKey + "=")
	if err != nil || len(key) != 32 {
		return nil, errors.New("push: EncodingAESKey is not valid base64 of 32 bytes")
	}
	return &Codec{appID: cfg.AppID, token: cfg.Token, key: key}, nil
}

// signature 是把参数按字典序排序后拼接的 SHA-1（十六进制）：算法由微信消息推送规定，不是自选的。
func signature(parts ...string) string {
	sorted := slices.Clone(parts)
	slices.Sort(sorted)
	sum := sha1.Sum([]byte(strings.Join(sorted, "")))
	return hex.EncodeToString(sum[:])
}

func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// VerifyURL 处理小程序后台提交配置时的 GET 校验：signature = SHA1(sort(token, timestamp, nonce))，通过时返回原样回写的
// echostr。
func (c *Codec) VerifyURL(q url.Values) (string, error) {
	if !equal(signature(c.token, q.Get("timestamp"), q.Get("nonce")), q.Get("signature")) || q.Get("echostr") == "" {
		return "", ErrInvalid
	}
	return q.Get("echostr"), nil
}

// envelope 是安全模式的 JSON 包体。
type envelope struct {
	ToUserName string `json:"ToUserName"`
	Encrypt    string `json:"Encrypt"`
}

// Decrypt 校验并解密一条推送：必须是安全模式（encrypt_type=aes），msg_signature = SHA1(sort(token, timestamp, nonce,
// Encrypt))；解密后明文末尾的 AppID 必须是本小程序。返回解密后的 JSON 明文。
func (c *Codec) Decrypt(q url.Values, body []byte) ([]byte, error) {
	if q.Get("encrypt_type") != "aes" || q.Get("msg_signature") == "" {
		return nil, fmt.Errorf("%w: not in safe mode", ErrInvalid)
	}
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil || env.Encrypt == "" {
		return nil, fmt.Errorf("%w: body is not a JSON envelope with Encrypt", ErrInvalid)
	}
	if !equal(signature(c.token, q.Get("timestamp"), q.Get("nonce"), env.Encrypt), q.Get("msg_signature")) {
		return nil, fmt.Errorf("%w: msg_signature mismatch", ErrInvalid)
	}
	msg, appID, err := c.open(env.Encrypt)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if !equal(appID, c.appID) {
		return nil, fmt.Errorf("%w: message is for app %q", ErrInvalid, appID)
	}
	return msg, nil
}

// open 解密 Encrypt：AES-256-CBC，IV 是密钥的前 16 字节，PKCS#7 按 32 字节填充；明文是 random(16) + len(4, 大端) + msg + appid。
func (c *Codec) open(encrypted string) (msg []byte, appID string, err error) {
	data, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, "", errors.New("ciphertext is not base64 of whole AES blocks")
	}
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, "", err
	}
	plain := make([]byte, len(data))
	cipher.NewCBCDecrypter(block, c.key[:aes.BlockSize]).CryptBlocks(plain, data)
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > 32 || pad > len(plain) || !bytes.Equal(plain[len(plain)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, "", errors.New("bad padding")
	}
	plain = plain[:len(plain)-pad]
	if len(plain) < 20 {
		return nil, "", errors.New("plaintext too short")
	}
	n := int(binary.BigEndian.Uint32(plain[16:20]))
	if n > len(plain)-20 {
		return nil, "", errors.New("bad message length")
	}
	return plain[20 : 20+n], string(plain[20+n:]), nil
}

// Reply 是加密后的应答包体（JSON）。
type Reply struct {
	Encrypt      string `json:"Encrypt"`
	MsgSignature string `json:"MsgSignature"`
	TimeStamp    int64  `json:"TimeStamp"`
	Nonce        string `json:"Nonce"`
}

// EncryptReply 把应答明文加密成安全模式的回包：Nonce 回填请求里的 nonce，TimeStamp 由调用方给（当前时刻），MsgSignature =
// SHA1(sort(token, TimeStamp, Nonce, Encrypt))。"success" 和空串不用加密，调用方直接回写。
func (c *Codec) EncryptReply(msg []byte, nonce string, timestamp int64) ([]byte, error) {
	random := make([]byte, 16)
	r := c.random
	if r == nil {
		r = rand.Reader
	}
	if _, err := io.ReadFull(r, random); err != nil {
		return nil, err
	}
	full := make([]byte, 0, 20+len(msg)+len(c.appID)+32)
	full = append(full, random...)
	full = binary.BigEndian.AppendUint32(full, uint32(len(msg))) // 应答远小于 4 GB，不会溢出
	full = append(full, msg...)
	full = append(full, c.appID...)
	pad := 32 - len(full)%32
	full = append(full, bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(full))
	cipher.NewCBCEncrypter(block, c.key[:aes.BlockSize]).CryptBlocks(out, full)
	encrypted := base64.StdEncoding.EncodeToString(out)
	ts := strconv.FormatInt(timestamp, 10)
	return json.Marshal(Reply{Encrypt: encrypted, MsgSignature: signature(c.token, ts, nonce, encrypted), TimeStamp: timestamp, Nonce: nonce})
}
