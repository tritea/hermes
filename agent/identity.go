// 本机身份密钥（票 24，security-design §5 B 层）：代理（电脑）启动时本地
// 生成/加载 ECDSA P-256 身份密钥（agent_identity.key，0600）。方向 2（代
// 理→客户端）用它给 permission.request 签名，防止伪造审批卡；服务器不存
// 任何密钥、不参与验签（信封转发）。线格式零歧义（与浏览器 WebCrypto
// ECDSA P-256 SHA-256 100% 互通）：
//   - 公钥：SPKI DER 的标准 base64（x509.MarshalPKIXPublicKey ↔
//     exportKey/importKey("spki")）
//   - 签名：IEEE P1363 裸 64 字节 r||s（32 字节大端 r + 32 字节大端 s）的
//     标准 base64——WebCrypto 的原生签名格式
//   - proxy_fp：SPKI DER 的 SHA-256 小写 64 位 hex；短指纹取前 8 位大写
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
)

// identityKeyPEMType 是本机身份密钥的 PEM 块类型（SEC1 EC 私钥）。
const identityKeyPEMType = "EC PRIVATE KEY"

// Identity 是代理的本机身份：私钥常驻内存，SPKI 与指纹在构造时算好。
type Identity struct {
	key  *ecdsa.PrivateKey
	spki []byte
	fp   string // lowercase 64-hex
}

// LoadOrGenerateIdentity 加载或生成本机身份密钥（文件缺失即生成，父目录
// 一并创建；0600——只属主可读写）。
func LoadOrGenerateIdentity(path string) (*Identity, error) {
	key, err := loadOrGenerateKey(path)
	if err != nil {
		return nil, err
	}
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal public key: %w", err)
	}
	sum := sha256.Sum256(spki)
	return &Identity{key: key, spki: spki, fp: hex.EncodeToString(sum[:])}, nil
}

// loadOrGenerateKey 读 PEM 私钥；读不到按新密钥生成并写回（0600）。
func loadOrGenerateKey(path string) (*ecdsa.PrivateKey, error) {
	if raw, err := os.ReadFile(path); err == nil {
		block, _ := pem.Decode(raw)
		if block == nil || block.Type != identityKeyPEMType {
			return nil, fmt.Errorf("identity key %s is not a %s PEM block", path, identityKeyPEMType)
		}
		key, err := x509.ParseECPrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("failed to parse identity key %s: %w", path, err)
		}
		return key, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("failed to generate identity key: %w", err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal identity key: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("failed to create identity dir: %w", err)
		}
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: identityKeyPEMType, Bytes: der})
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		return nil, fmt.Errorf("failed to write identity key %s: %w", path, err)
	}
	return key, nil
}

// PublicKeyBase64 返回 SPKI DER 的标准 base64（客户端 importKey("spki") 直接收）。
func (i *Identity) PublicKeyBase64() string {
	return base64.StdEncoding.EncodeToString(i.spki)
}

// Fingerprint 返回 proxy_fp：SPKI DER 的 SHA-256 小写 hex（64 位）。
func (i *Identity) Fingerprint() string { return i.fp }

// FingerprintShort 返回人类短指纹：前 8 位 hex 大写（控制台/配对串展示）。
func (i *Identity) FingerprintShort() string {
	return strings.ToUpper(i.fp[:8])
}

// Sign 对消息做 ECDSA P-256 SHA-256 签名，返回 P1363 裸 r||s 的标准 base64。
// r/s 左侧补零到 32 字节：WebCrypto 的签名恒为 64 字节，两侧格式必须一致。
func (i *Identity) Sign(msg []byte) (string, error) {
	sum := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, i.key, sum[:])
	if err != nil {
		return "", fmt.Errorf("failed to sign: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32]) // 大端、左侧补零
	s.FillBytes(sig[32:])
	return base64.StdEncoding.EncodeToString(sig), nil
}

// VerifyP1363 用 base64 SPKI 公钥验一枚 P1363 裸 r||s（base64）签名：格式
// 不对、公钥不是 P-256、签名无效一律 false（布尔收口，校验路径不泄漏细节）。
func VerifyP1363(pubB64 string, msg []byte, sigB64 string) bool {
	pubRaw, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil {
		return false
	}
	pubAny, err := x509.ParsePKIXPublicKey(pubRaw)
	if err != nil {
		return false
	}
	pub, ok := pubAny.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return false
	}
	sigRaw, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil || len(sigRaw) != 64 {
		return false
	}
	var r, s big.Int
	r.SetBytes(sigRaw[:32])
	s.SetBytes(sigRaw[32:])
	sum := sha256.Sum256(msg)
	return ecdsa.Verify(pub, sum[:], &r, &s)
}

// ValidP256PublicKey 报告 base64 SPKI 公钥是否是合法的 P-256 公钥（配对
// 时校验客户端公钥用——不能配对成功后验签才发现坏钥）。
func ValidP256PublicKey(pubB64 string) bool {
	raw, err := base64.StdEncoding.DecodeString(pubB64)
	if err != nil {
		return false
	}
	pub, err := x509.ParsePKIXPublicKey(raw)
	if err != nil {
		return false
	}
	pk, ok := pub.(*ecdsa.PublicKey)
	return ok && pk.Curve == elliptic.P256()
}
