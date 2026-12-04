package crypto

import (
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
)

// Keyring 是记录级加密的主密钥表：编号 → 32 字节密钥。
// 配置里有多个密钥：加密只用激活的编号，解密按记录里的编号选择，
// 轮换 = 增加新编号并激活，旧数据按旧编号解开。
type Keyring struct {
	keys   map[string][]byte
	active string
}

// NewKeyring 解码 base64 主密钥表，校验每个值解码后恰好 32 字节、
// active 指向表里的编号。错误信息只含编号与长度，不回显密钥值。
func NewKeyring(masterKeys map[string]string, active string) (*Keyring, error) {
	if len(masterKeys) == 0 {
		return nil, errors.New("crypto.master_keys 不能为空：至少一个 32 字节 base64 实际测试密钥")
	}
	if active == "" {
		return nil, errors.New("crypto.active_key 不能为空：当前加密用的密钥编号")
	}
	keys := make(map[string][]byte, len(masterKeys))
	for _, id := range slices.Sorted(maps.Keys(masterKeys)) {
		raw, err := base64.StdEncoding.DecodeString(masterKeys[id])
		if err != nil {
			return nil, fmt.Errorf("crypto.master_keys.%s 不是合法 base64: %w", id, err)
		}
		if len(raw) != 32 {
			return nil, fmt.Errorf("crypto.master_keys.%s 解码后是 %d 字节，必须恰好 32 字节", id, len(raw))
		}
		keys[id] = raw
	}
	if _, ok := keys[active]; !ok {
		return nil, fmt.Errorf("crypto.active_key 所指的编号 %q 不在密钥表里", active)
	}
	return &Keyring{keys: keys, active: active}, nil
}
