// 规范化 JSON（票 24，security-design §5 B 层）：客户端→代理与代理→服务
// 器的全部签名串都建立在“同一字节序列”上——键排序、无多余空白、不转义
// HTML（enc.SetEscapeHTML(false)，与 JS 递归排序键的 JSON.stringify 逐字
// 节一致）。共享测试向量在 canonical_test.go 与
// frontend/src/security/__tests__/canonical.spec.ts 两侧各一份，改一边必
// 须同步另一边。
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// CanonicalJSON 把任意可序列化值折成规范形态：对象键按字典序排列、无多
// 余空白、HTML 敏感字符（<、>、&）原样保留。实现走“标准序列化 → 按
// json.Number 解回树 → SetEscapeHTML(false) 再编码”三步：第一步消灭输入
// 形态差异（结构体/map/RawMessage），第二步保住数值字面量（时间戳等大整
// 数不被浮点化），第三步产出与 JSON.stringify 一致的无 HTML 转义文本。
// 已知平台差异（对照表，注释即契约）：JS 对 \b \f 用短转义、Go 用
// \u0008/\u000c——工具输入与对话文本不出现这两个控制字符，共享向量锁住
// 其余全部形态。
func CanonicalJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal value for canonicalization: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // WHY：数值按字面量保形，不落 float64
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, fmt.Errorf("failed to decode for canonicalization: %w", err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // WHY：JSON.stringify 不转义 <>&，两侧必须一致
	if err := enc.Encode(tree); err != nil {
		return nil, fmt.Errorf("failed to encode canonical form: %w", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil // Encoder 会在结尾补换行，剥掉
}
