package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
)

// 记录级加密，与 system-design.md 第 4 节一致：
// 明文用 AES-256-GCM 加密；每条记录随机生成 32 字节盐，用 HKDF-SHA256
// 从主密钥和盐派生记录密钥。派生上下文（同时是 GCM 的 AAD）是表名、
// 字段名、记录 ID、属主 ID，密文挪到别的记录上就解不开。
// 存储布局依次是：1 字节版本(=1) | 1 字节 keyID 长度 | keyID |
// 32 字节盐 | 12 字节随机数 | 密文+16 字节 tag。
const (
	recordVersion   = 1
	recordSaltSize  = 32
	recordNonceSize = 12
	recordKeySize   = 32
)

// infoSeparator 连接派生上下文的各部分。\x1f 是控制字符，字段值里不会出现，
// 四个分量不会在派生上下文里混淆（"a"+"bc" 与 "ab"+"c" 得到不同结果）。
const infoSeparator = "\x1f"

// Seal 加密一条记录：用 active 主密钥派生记录密钥，AES-256-GCM，
// 派生上下文同时作 GCM 的 AAD。
func (k *Keyring) Seal(table, field, recordID, owner string, plaintext []byte) ([]byte, error) {
	salt, nonce, err := freshSaltNonce()
	if err != nil {
		return nil, err
	}
	inf := contextInfo(table, field, recordID, owner)
	key, err := deriveRecordKey(k.keys[k.active], salt, inf)
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plaintext, []byte(inf))
	return buildRecord(k.active, salt, nonce, ct), nil
}

// Open 解密一条记录：按记录里的 keyID 选主密钥重派生。
// 表、字段、记录 ID、属主任一不匹配，AAD 校验失败，返回错误。
func (k *Keyring) Open(table, field, recordID, owner string, blob []byte) ([]byte, error) {
	keyID, salt, nonce, ct, err := parseRecord(blob)
	if err != nil {
		return nil, err
	}
	master, ok := k.keys[keyID]
	if !ok {
		return nil, fmt.Errorf("记录密文用的 keyID %q 不在密钥表里：可能来自已删除的密钥或别的实例", keyID)
	}
	inf := contextInfo(table, field, recordID, owner)
	key, err := deriveRecordKey(master, salt, inf)
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	pt, err := gcm.Open(nil, nonce, ct, []byte(inf))
	if err != nil {
		return nil, fmt.Errorf("解密失败：表、字段、记录 ID、属主任一不匹配都会走到这里: %w", err)
	}
	return pt, nil
}

// RecordKeyID 取密文里的密钥编号：轮换命令用它找出还不是激活编号的行，
// 不解密就能按编号跳过（resumable：已在新编号上的行不再重写）。
func RecordKeyID(blob []byte) (string, error) {
	keyID, _, _, _, err := parseRecord(blob)
	return keyID, err
}

// ActiveID 返回当前用于加密的密钥编号。
func (k *Keyring) ActiveID() string { return k.active }

// contextInfo 拼派生上下文：表名、字段名、记录 ID、属主 ID。
// 同时是 HKDF 的 info 与 GCM 的 AAD。
func contextInfo(table, field, recordID, owner string) string {
	return table + infoSeparator + field + infoSeparator + recordID + owner
}

// buildRecord 按固定布局拼存储内容：版本、keyID 长度、keyID、盐、随机数、密文。
func buildRecord(keyID string, salt, nonce, ct []byte) []byte {
	out := make([]byte, 0, 2+len(keyID)+len(salt)+len(nonce)+len(ct))
	out = append(out, recordVersion, byte(len(keyID)))
	out = append(out, keyID...)
	out = append(out, salt...)
	out = append(out, nonce...)
	return append(out, ct...)
}

// freshSaltNonce 生成 32 字节盐与 12 字节随机数。
func freshSaltNonce() ([]byte, []byte, error) {
	salt := make([]byte, recordSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, fmt.Errorf("failed to generate salt: %w", err)
	}
	nonce := make([]byte, recordNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("failed to generate nonce: %w", err)
	}
	return salt, nonce, nil
}

// deriveRecordKey 用 HKDF-SHA256 从主密钥和盐派生 32 字节记录密钥。
func deriveRecordKey(master, salt []byte, info string) ([]byte, error) {
	key, err := hkdf.Key(sha256.New, master, salt, info, recordKeySize)
	if err != nil {
		return nil, fmt.Errorf("failed to derive record key: %w", err)
	}
	return key, nil
}

// newGCM 用 32 字节记录密钥建 AES-256-GCM。
func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("failed to create cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCM: %w", err)
	}
	return gcm, nil
}

// parseRecord 按固定布局切出 keyID、盐、随机数与密文。
func parseRecord(blob []byte) (keyID string, salt, nonce, ct []byte, err error) {
	if len(blob) < 2 {
		return "", nil, nil, nil, errors.New("记录密文太短：缺少版本或 keyID 长度")
	}
	if blob[0] != recordVersion {
		return "", nil, nil, nil, fmt.Errorf("记录密文版本 %d 不支持，只支持版本 %d", blob[0], recordVersion)
	}
	idLen := int(blob[1])
	if len(blob) < 2+idLen+recordSaltSize+recordNonceSize {
		return "", nil, nil, nil, errors.New("记录密文太短：编号、盐、随机数或密文不完整")
	}
	keyID = string(blob[2 : 2+idLen])
	rest := blob[2+idLen:]
	salt = rest[:recordSaltSize]
	nonce = rest[recordSaltSize : recordSaltSize+recordNonceSize]
	ct = rest[recordSaltSize+recordNonceSize:]
	return keyID, salt, nonce, ct, nil
}
