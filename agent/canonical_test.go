// 规范化 JSON 的用例（票 24，BDD）：Go 与前端 TS（canonicalJSON）必须对
// 同一输入产出逐字节一致的规范形态——签名串的一致性全靠它。向量与
// frontend/src/security/__tests__/canonical.spec.ts 共用（改一边必须同步
// 另一边）：嵌套对象、数组、HTML 敏感字符（<>& 不转义）、unicode。
package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// canonicalVectorInput 与 canonicalVectorGolden 是跨平台共享的测试向量：
// 键乱序、嵌套对象、数组、HTML 敏感字符、unicode 全覆盖。
func canonicalVectorInput() map[string]any {
	return map[string]any{
		"b":       2,
		"a":       1,
		"num":     1.5,
		"html":    `<a>&"b"</a>`,
		"unicode": "中文🚀",
		"nested": map[string]any{
			"y": true,
			"x": nil,
			"z": []any{3, map[string]any{"k": "v"}},
		},
	}
}

const canonicalVectorGolden = `{"a":1,"b":2,"html":"<a>&\"b\"</a>","nested":{"x":null,"y":true,"z":[3,{"k":"v"}]},"num":1.5,"unicode":"中文🚀"}`

// TestCanonicalJSON_Vector 锁死共享向量：键排序、无空白、HTML 不转义、
// unicode 原样——TS 侧的 canonicalJSON 对同一输入产出同一字符串。
func TestCanonicalJSON_Vector(t *testing.T) {
	got, err := CanonicalJSON(canonicalVectorInput())
	require.NoError(t, err)
	assert.Equal(t, canonicalVectorGolden, string(got))
}

// TestCanonicalJSON_StructAndRaw 结构体与 json.RawMessage 也能进规范化：
// 权限路径的 tool_input 以 RawMessage 传输，规范化后键序与转义必须和
// 前端解析对象后的 canonicalJSON 一致。
func TestCanonicalJSON_StructAndRaw(t *testing.T) {
	type payload struct {
		CWD  string `json:"cwd"`
		Text string `json:"text"`
	}
	got, err := CanonicalJSON(payload{CWD: `C:\work`, Text: "第一条 <消息>"})
	require.NoError(t, err)
	assert.Equal(t, `{"cwd":"C:\\work","text":"第一条 <消息>"}`, string(got))

	raw, err := CanonicalJSON(json.RawMessage(`{"b":2,"a":1}`))
	require.NoError(t, err)
	assert.Equal(t, `{"a":1,"b":2}`, string(raw))
}

// TestCanonicalJSON_NumberStability 数值保形：json.Number 的字面量在规范
// 化往返里不变（时间戳等大整数不被浮点化）。
func TestCanonicalJSON_NumberStability(t *testing.T) {
	got, err := CanonicalJSON(map[string]any{"ts": json.Number("1731500000"), "small": 3})
	require.NoError(t, err)
	assert.Equal(t, `{"small":3,"ts":1731500000}`, string(got))
}
