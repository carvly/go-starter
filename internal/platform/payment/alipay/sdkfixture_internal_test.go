package alipay

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"testing"

	platformcrypto "app.local/internal/platform/crypto"
)

// 官方 SDK（alipay-sdk-java-all，v2/src/test/java/com/alipay/api/internal/util/AlipaySignatureTest.java）的"从响应里取出
// 被签名原文"样例：嵌套对象、数组、键和值里的成对或不成对花括号、转义的引号、连续的反斜杠和空白都要原样取出。加密响应和
// 随机输入两类没有照搬（不用响应加密）。这是和支付宝两边都认的外部基准，不是和假网关自洽。
func TestResponseNode_OfficialSDKFixtures(t *testing.T) {
	const sig = `,"sign":"TS355N0QjK1r9GyD4YOsG5esszSUhESgwu1q5"}`
	for name, node := range map[string]string{
		"普通":           `{"code":"10000","msg":"Success","out_trade_no":"20150320010101001","trade_no":"2019062322001446881000041395"}`,
		"嵌套对象":         `{"code":"10000","msg":"Success","nested":{"a":1,"b":"2"},"out_trade_no":"20150320010101001","trade_no":"2019062322001446881000041395"}`,
		"嵌套数组":         `{"code":"10000","msg":"Success","nested":{"a":1,"b":"2","array":["1","2","3"]},"out_trade_no":"20150320010101001","trade_no":"2019062322001446881000041395"}`,
		"值里有成对花括号":     `{"code":"10000","msg":"Success","nested":{"a":1,"b":"2","array":["1","2","3"]},"out_trade_no":"201{5}0320010101001{}","trade_no":"2019062322001446881000041395"}`,
		"键里有成对花括号":     `{"code":"10000","msg":"Success","nested":{"a":1,"b":"2","array":["1","2","3"]},"out_{trade}_{no}":"201{5}0320010101001{}","trade_no":"2019062322001446881000041395"}`,
		"值里有不成对花括号":    `{"code":"100}00","msg":"Suc}cess","nested":{"a":1,"b":"2","array":["{1","2","3"]},"out_{trade}_{no}":"201{5}0320010101001{}","trade_no":"2019062{322001446881000041395"}`,
		"键里有不成对花括号":    `{"co{de":"100}00","ms}g":"Suc}cess","ne{sted":{"a":1,"b":"2","array":["{1","2","3"]},"{out_{trade}_{no}":"201{5}0320010101001{}","trade_no}":"2019062{322001446881000041395"}`,
		"不成对花括号和转义引号":  `{"co{de":"100}00","ms}g":"Suc\"}cess","ne{sted":{"a":1,"b":"2","array":["\"{1","2","3"]},"{out_{trade}_{no}":"201{5\"}0320010101001{}","trade_no}":"20\"19062{322001446881000041395"}`,
		"引号前偶数个反斜杠和空白": `{"code":"10000\\",         "msg": "Success",         "\\out_trade_no\\": "\\\\20150320010101001\\\\",         "trade_no": "2019062322001446881000041395"     }`,
	} {
		raw, got, err := responseNode("alipay.trade.create", []byte(`{"alipay_trade_create_response":`+node+sig))
		if err != nil || string(raw) != node || got != "TS355N0QjK1r9GyD4YOsG5esszSUhESgwu1q5" {
			t.Errorf("%s：取出 %s %q %v", name, raw, got, err)
		}
	}
}

// 官方 SDK（asymmetric/RSA2EncryptorTest.java）的密钥对是开放平台工具生成的格式（PKCS8 私钥、PKIX 公钥）：能解析，
// 并且按 RSA2（SHA256WithRSA）签名、验签互通。
func TestOfficialKeyFormat(t *testing.T) {
	const pub = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAmeSS5CuS2TVihjixfsRSawDDa1U+X5x" +
		"/7lH0dpNY0snXZA0zCvTn4MMq0rRkAz6uMsOeRnsRdcRdSpaZZ6kNQWXBEE1xtsPewzK2uNlNRfi4vC0FdqwOGeZMzPU5jx67cg4FP6uNu9IS" +
		"/LpUZJgjGHXLJW9r/H7axi6DNs1hLUBOpBACB5PYZNqcsMs0mhgfTK6rZCylmIwfuGwLkvOBB0Iiq4KABs2FO7aZX0epr2q66JOtyuw0KreMzi4" +
		"/0MjVc78REcQs+fXM5rHzuIS1HTW1hamnv1tI2gG3oW3MyN+nsxyHYWJCfeADhtvjOLrvjbR8RhLkaNy2+4xKmaqt4QIDAQAB"
	const priv = "MIIEvAIBADANBgkqhkiG9w0BAQEFAASCBKYwggSiAgEAAoIBAQCZ5JLkK5LZNWKGOLF+xFJrAMNrVT5fnH" +
		"/uUfR2k1jSyddkDTMK9OfgwyrStGQDPq4yw55GexF1xF1KlplnqQ1BZcEQTXG2w97DMra42U1F+Li8LQV2rA4Z5kzM9TmPHrtyDgU" +
		"/q4270hL8ulRkmCMYdcslb2v8ftrGLoM2zWEtQE6kEAIHk9hk2pywyzSaGB9MrqtkLKWYjB+4bAuS84EHQiKrgoAGzYU7tplfR6mvarrok63K7DQqt4zOLj" +
		"/QyNVzvxERxCz59czmsfO4hLUdNbWFqae/W0jaAbehbczI36ezHIdhYkJ94AOG2+M4uu+NtHxGEuRo3Lb7jEqZqq3hAgMBAAECggEAGwLaoX" +
		"/ga42KOILU7KoqySs+IaW5p/CBJ+Rsoy9jpMPWsXH7po2r8XBwIMGW2Fb1HmXlbvuE6gXIViIu1NoAQJ1KkMD3F5wzilFpbvJ9NK3eRvEkB1tVskgQ7NyR" +
		"+MPtJKy/URicbP4HZSKTU4C8kDuEp5JyAsSFQ8nAMCtGRjm++IvMxfytck8WndK20di7P5hYhRr0wpqem8jP5cf8KKj7uch/bqmDHg0cnQa8rCG4HMoLNeR8O" +
		"/tLo59tjAAlw+0H386Qe1vovOmDSPlGw4TmwgKlPgZJCL9NYXStQjdo+cb7Syvks1wSdybVwu2DEcEnE/+Rwcl4fXqg4Qj6vQKBgQD3HQNoB/M0b4YMYpPHVRu" +
		"+g3HjzEyRZxLdiVvcHSdYE9RBl0xVVHIK9+Vvn6mxWol2IvKTaP7nZplvN/qSmXt4aUphSlOMwPPU/omIj6xnFBrrsFRpuDr0Bv" +
		"/xQV7kllDtnd39XuxHw8OAZZnIg7jZ1ql" +
		"/TPJmy5JoWH0YIhpQxwKBgQCfbVmHu1x2q2jLkp8IOBDOXN1CJFEBCpudmUFJgfONgdYRn1hj6THuqyoaDjyFll4uTikgQmBERsmfHO66BoDvApqz5l1eaonsI05nUiNJuP5t5k37RR3+Rgku2Iu99bKCPakSkDL+l//aAjpcivZVjxFhDQIvSnle1vpQXPM0FwKBgBq52JR3x6X0KdtNDg6Q9d80+Cxa/Cz9qNys7nJv9MFh46L0ah0QdQUaqoXYDtJPqG5OeU3YHTmJry6IL2GLl/795D2BfGfMtpJitR0/7LV5RzAWcgq9EiMyXpwJJeozF62bVVcB3Swl0A8i7e7x0Bw/SzWpbM4RVlRSvbTOe2ohAoGAKhRgtzS62Q+xH1pZ43944B8ev2B6iP3VySk0VESallUYvZoDaIuahFZlTG9JhjEENtCmhj8+zYapnPe0AyHIUk2rq6Q4LL2OHefLv/WsHr9XWIabOqEpo3202sqJR+Bb94hy4dVxwEU6YL6JzPdYwYh7m9QlKXpMwr2XYDLIdo0CgYBA0dOk3jaycvkHlnsjNFXNyjinKApqN4uyVaq1ybE2p6irv40oOc0cLeD8pUMbPsYwkPFikQTEcTjmTnQbJxftNz8O3yK+SBs423wJppbP/ohqd+TojR3YyMVEXz9C+U+osqg/ezk1zALF6NV1xUnbsCvtOuR2Avz6F+7AqDw0XQ=="
	k, err := platformcrypto.ParseRSAPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	p, err := platformcrypto.ParseRSAPublicKey(pub)
	if err != nil || !p.Equal(&k.PublicKey) {
		t.Fatalf("公钥和私钥不是一对：%v", err)
	}
	c := &Client{cfg: Config{PrivateKey: k, AlipayPublicKey: p}}
	sig, err := c.sign("app_id=2014072300007148&method=alipay.trade.query")
	if err != nil || c.verify("app_id=2014072300007148&method=alipay.trade.query", sig) != nil {
		t.Fatalf("签名、验签：%v", err)
	}
	sum := sha256.Sum256([]byte("app_id=2014072300007148&method=alipay.trade.query"))
	if rsa.VerifyPKCS1v15(p, crypto.SHA256, sum[:], mustB64(t, sig)) != nil {
		t.Error("签名是标准的 SHA256WithRSA（PKCS#1 v1.5）")
	}
}

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
