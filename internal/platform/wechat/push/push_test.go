package push

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
)

// 官方文档"消息解密方式为安全模式"一节的示例：Token、EncodingAESKey、AppID、URL 参数、包体、明文、回包都来自文档。
const (
	docToken  = "AAAAA"
	docAESKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	docAppID  = "wxba5fad812f8e6fb9"
	docBody   = `{"ToUserName":"gh_97417a04a28d","Encrypt":"+qdx1OKCy+5JPCBFWw70tm0fJGb2Jmeia4FCB7kao+/Q5c/ohsOzQHi8khUOb05JCpj0JB4RvQMkUyus8TPxLKJGQqcvZqzDpVzazhZv6JsXUnnR8XGT740XgXZUXQ7vJVnAG+tE8NUd4yFyjPy7GgiaviNrlCTj+l5kdfMuFUPpRSrfMZuMcp3Fn2Pede2IuQrKEYwKSqFIZoNqJ4M8EajAsjLY2km32IIjdf8YL/P50F7mStwntrA2cPDrM1kb6mOcfBgRtWygb3VIYnSeOBrebufAlr7F9mFUPAJGj04="}`
	docPlain  = `{"ToUserName":"gh_97417a04a28d","FromUserName":"o9AgO5Kd5ggOC-bXrbNODIiE3bGY","CreateTime":1714112445,"MsgType":"event","Event":"debug_demo","debug_str":"hello world"}`
)

func docQuery() url.Values {
	return url.Values{
		"signature": {"6c5c811b55cc85e0e1b54100749188c20beb3f5d"}, "timestamp": {"1714112445"}, "nonce": {"415670741"},
		"openid": {"o9AgO5Kd5ggOC-bXrbNODIiE3bGY"}, "encrypt_type": {"aes"}, "msg_signature": {"046e02f8204d34f8ba5fa3b1db94908f3df2e9b3"},
	}
}

func docCodec(t *testing.T, appID string) *Codec {
	t.Helper()
	c, err := New(Config{AppID: appID, Token: docToken, EncodingAESKey: docAESKey})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDecrypt_OfficialExample(t *testing.T) {
	got, err := docCodec(t, docAppID).Decrypt(docQuery(), []byte(docBody))
	if err != nil || string(got) != docPlain {
		t.Fatalf("解密 = %s %v", got, err)
	}
}

func TestDecrypt_Rejects(t *testing.T) {
	for name, tc := range map[string]struct {
		appID string
		query func(url.Values)
		body  string
	}{
		"别的小程序的推送": {appID: "wx0000000000000000", body: docBody},
		"明文模式":     {appID: docAppID, query: func(q url.Values) { q.Del("encrypt_type"); q.Del("msg_signature") }, body: docBody},
		"签名不对":     {appID: docAppID, query: func(q url.Values) { q.Set("msg_signature", strings.Repeat("0", 40)) }, body: docBody},
		"时间戳被改":    {appID: docAppID, query: func(q url.Values) { q.Set("timestamp", "1714112446") }, body: docBody},
		"密文被改":     {appID: docAppID, body: strings.Replace(docBody, "+qdx", "+qdy", 1)},
		"XML 包体":   {appID: docAppID, body: `<xml><Encrypt><![CDATA[x]]></Encrypt></xml>`},
	} {
		q := docQuery()
		if tc.query != nil {
			tc.query(q)
		}
		if _, err := docCodec(t, tc.appID).Decrypt(q, []byte(tc.body)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s：%v", name, err)
		}
	}
}

func TestEncryptReply_OfficialExample(t *testing.T) {
	c := docCodec(t, docAppID)
	c.random = strings.NewReader("707722b803182950")
	got, err := c.EncryptReply([]byte(`{"demo_resp":"good luck"}`), "415670741", 1713424427)
	if err != nil {
		t.Fatal(err)
	}
	var r Reply
	if err := json.Unmarshal(got, &r); err != nil {
		t.Fatal(err)
	}
	want := Reply{Encrypt: "ELGduP2YcVatjqIS+eZbp80MNLoAUWvzzyJxgGzxZO/5sAvd070Bs6qrLARC9nVHm48Y4hyRbtzve1L32tmxSQ==",
		MsgSignature: "1b9339964ed2e271e7c7b6ff2b0ef902fc94dea1", TimeStamp: 1713424427, Nonce: "415670741"}
	if r != want {
		t.Fatalf("回包 = %+v\nwant %+v", r, want)
	}
	if !bytes.Contains(got, []byte(`"Nonce":"415670741"`)) {
		t.Fatalf("Nonce 回填成字符串：%s", got)
	}
}

func TestVerifyURL(t *testing.T) {
	c := docCodec(t, docAppID)
	// 官方"发起验证"示例：Token=AAAAA。
	q := url.Values{"signature": {"f464b24fc39322e44b38aa78f5edd27bd1441696"}, "echostr": {"4375120948345356249"},
		"timestamp": {"1714036504"}, "nonce": {"1514711492"}}
	if got, err := c.VerifyURL(q); err != nil || got != "4375120948345356249" {
		t.Fatalf("校验通过回写 echostr：%q %v", got, err)
	}
	q.Set("nonce", "1514711493")
	if _, err := c.VerifyURL(q); !errors.Is(err, ErrInvalid) {
		t.Fatalf("签名不对：%v", err)
	}
}
