package wechatpay

import "testing"

// 官方 SDK（wechatpay-go，utils/aes_test.go）的 AEAD_AES_GCM 解密样例：密文末尾带 16 字节认证标签，nonce、附加数据参与
// 认证。样例的密钥是 16 字节（AES-128），生产的 APIv3 密钥是 32 字节（AES-256），两者的分组模式和数据布局相同，所以它核对
// 的是我们对"密文 + 标签、nonce、附加数据"的理解，是和微信支付两边都认的外部基准，不是和假服务器自洽。
func TestDecrypt_OfficialSDKFixture(t *testing.T) {
	c := &Client{cfg: Config{APIv3Key: "testAPIv3Key0000"}}
	r := Resource{
		Algorithm: "AEAD_AES_256_GCM", Ciphertext: "FsdXzxryWfKwvLJKf8LG/ToRPTRh8RN9wROC",
		Nonce: "wCq51qZv4Yfg", AssociatedData: "Dl56FrqWQJF1t9LtC3vEUsniZKvbqdR8",
	}
	plain, err := c.decrypt(r)
	if err != nil || string(plain) != "Hello World" {
		t.Fatalf("decrypt = %q %v", plain, err)
	}
	r.AssociatedData = "other"
	if _, err := c.decrypt(r); err == nil {
		t.Error("附加数据不符时解密失败")
	}
}
