package function

import (
	"encoding/base64"
	"testing"
)

// TestInitCryptoHMACKeyInjection 验证 HMAC_KEY 环境变量注入通道：
// 注入非空 hmacKeyStr 后，签名与验签必须使用新密钥（部署密钥不再依赖编译期烧录）。
func TestInitCryptoHMACKeyInjection(t *testing.T) {
	origKey := hmacKey
	t.Cleanup(func() { hmacKey = origKey })

	token := "unit-test-token"
	oldSig := GenerateTokenSignature(token)

	if err := InitCrypto("", "", "", "test-hmac-key-2026"); err != nil {
		t.Fatalf("InitCrypto 返回错误: %v", err)
	}
	newSig := GenerateTokenSignature(token)

	if newSig == oldSig {
		t.Fatal("注入 HMAC 密钥后签名未变化，注入通道未生效")
	}
	if !VerifyTokenSignature(token, newSig) {
		t.Fatal("新密钥签名未通过 VerifyTokenSignature 验证")
	}
}

// TestInitCryptoSM4KeyInjection 验证 SM4_KEY 以 Base64 形式注入后加解密使用新密钥。
func TestInitCryptoSM4KeyInjection(t *testing.T) {
	origKey := sm4Key
	t.Cleanup(func() { sm4Key = origKey })

	token := "unit-test-session"
	oldToken, err := GenerateToken(token)
	if err != nil {
		t.Fatalf("GenerateToken 失败: %v", err)
	}

	encoded := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	if err := InitCrypto("", "", encoded, ""); err != nil {
		t.Fatalf("InitCrypto 返回错误: %v", err)
	}

	newToken, err := GenerateToken(token)
	if err != nil {
		t.Fatalf("注入后 GenerateToken 失败: %v", err)
	}
	if newToken == oldToken {
		t.Fatal("注入 SM4 密钥后 token 未变化，注入通道未生效")
	}
	got, err := DecryptToken(newToken)
	if err != nil {
		t.Fatalf("注入后 DecryptToken 失败: %v", err)
	}
	if got != token {
		t.Fatalf("往返解密不一致: got=%q want=%q", got, token)
	}
}

// TestInitCryptoSM4KeyRejectsBadLength 固化坑：16 个字母数字裸串恰好是合法
// Base64（解码出 12 字节），必须报错拒绝而非静默使用，配置侧须传 Base64 编码值。
func TestInitCryptoSM4KeyRejectsBadLength(t *testing.T) {
	origKey := sm4Key
	t.Cleanup(func() { sm4Key = origKey })

	err := InitCrypto("", "", "1234567890123456", "")
	if err == nil {
		t.Fatal("16 字符裸串会被 Base64 误解码为 12 字节，应返回错误")
	}
}
