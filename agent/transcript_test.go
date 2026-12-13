// transcript 解析的纯逻辑用例（票 20）：user/assistant 文本提取、tool_use
// 摘要行、tool_result 一行摘要、thinking 与内部结构跳过、时间戳保留与缺
// 失回退、坏行/空行容错、行数上限。全部表驱动，不碰磁盘（reader 注入）。
package main

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lineOf 组装一行 transcript JSON（timestamp 可选）。
func lineOf(typ, ts, role, content string) string {
	b := strings.Builder{}
	b.WriteString(`{"type":"` + typ + `"`)
	if ts != "" {
		b.WriteString(`,"timestamp":"` + ts + `"`)
	}
	b.WriteString(`,"message":{"role":"` + role + `","content":` + content + `}}`)
	return b.String()
}

func TestParseTranscriptMessages(t *testing.T) {
	fallback := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	early := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	later := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		content string
		lines   []string
		want    []transcriptMessage
	}{
		{
			name:    "user 字符串内容与 assistant 文本按原顺序提取",
			content: "",
			lines: []string{
				lineOf("user", "2026-12-13T01:00:00Z", "user", `"帮我看看日志"`),
				lineOf("assistant", "2026-12-13T02:00:00Z", "assistant", `[{"type":"text","text":"日志没有异常"}]`),
			},
			want: []transcriptMessage{
				{Role: "user", Text: "帮我看看日志", CreatedAt: early},
				{Role: "assistant", Text: "日志没有异常", CreatedAt: later},
			},
		},
		{
			name:    "assistant 多文本块聚合成一条（与实况上传同形）",
			content: "",
			lines: []string{
				lineOf("assistant", "2026-12-13T01:00:00Z", "assistant",
					`[{"type":"text","text":"第一段"},{"type":"text","text":"第二段"}]`),
			},
			want: []transcriptMessage{
				{Role: "assistant", Text: "第一段\n\n第二段", CreatedAt: early},
			},
		},
		{
			name:    "tool_use 折摘要行，thinking 不上传",
			content: "",
			lines: []string{
				lineOf("assistant", "2026-12-13T01:00:00Z", "assistant",
					`[{"type":"thinking","thinking":"内部推理"},{"type":"tool_use","name":"Bash","input":{"command":"echo hi"}}]`),
			},
			want: []transcriptMessage{
				{Role: "assistant", Text: "调用工具 Bash：command=echo hi", CreatedAt: early},
			},
		},
		{
			name:    "user 行的 tool_result 折一行摘要",
			content: "",
			lines: []string{
				lineOf("user", "2026-12-13T01:00:00Z", "user",
					`[{"type":"tool_result","content":"line1\nline2"}]`),
			},
			want: []transcriptMessage{
				{Role: "user", Text: "工具结果：line1 line2", CreatedAt: early},
			},
		},
		{
			name:    "tool_result 出错标 prefix",
			content: "",
			lines: []string{
				lineOf("user", "2026-12-13T01:00:00Z", "user",
					`[{"type":"tool_result","is_error":true,"content":"boom"}]`),
			},
			want: []transcriptMessage{
				{Role: "user", Text: "工具出错：boom", CreatedAt: early},
			},
		},
		{
			name:    "user 多文本块逐块成消息",
			content: "",
			lines: []string{
				lineOf("user", "2026-12-13T01:00:00Z", "user",
					`[{"type":"text","text":"块一"},{"type":"text","text":"块二"}]`),
			},
			want: []transcriptMessage{
				{Role: "user", Text: "块一", CreatedAt: early},
				{Role: "user", Text: "块二", CreatedAt: early},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Join(tc.lines, "\n")
			got, err := parseTranscriptMessages(strings.NewReader(raw), fallback)
			require.NoError(t, err)
			require.Len(t, got, len(tc.want))
			for i := range tc.want {
				assert.Equal(t, tc.want[i].Role, got[i].Role)
				assert.Equal(t, tc.want[i].Text, got[i].Text)
				assert.True(t, tc.want[i].CreatedAt.Equal(got[i].CreatedAt), "ts %s != %s", tc.want[i].CreatedAt, got[i].CreatedAt)
			}
		})
	}
}

func TestParseTranscriptMessages_EdgeCases(t *testing.T) {
	fallback := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)

	t.Run("缺失时间戳沿用上一条的，首条回退 fallback", func(t *testing.T) {
		raw := strings.Join([]string{
			lineOf("user", "", "user", `"没有时间戳"`),
			lineOf("assistant", "2026-12-13T03:00:00Z", "assistant", `[{"type":"text","text":"后者"}]`),
		}, "\n")
		got, err := parseTranscriptMessages(strings.NewReader(raw), fallback)
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.True(t, got[0].CreatedAt.Equal(fallback), "首条缺失回退 fallback")
		assert.True(t, got[1].CreatedAt.Equal(time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)))
	})

	t.Run("非 user/assistant 行与坏行跳过", func(t *testing.T) {
		raw := strings.Join([]string{
			`{"type":"summary","summary":"一段摘要"}`,
			`{broken json`,
			``,
			lineOf("user", "2026-12-13T01:00:00Z", "user", `"正文"`),
		}, "\n")
		got, err := parseTranscriptMessages(strings.NewReader(raw), fallback)
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "正文", got[0].Text)
	})

	t.Run("只有内部结构的行不产出消息", func(t *testing.T) {
		raw := lineOf("assistant", "2026-12-13T01:00:00Z", "assistant", `[{"type":"thinking","thinking":"..."}]`)
		got, err := parseTranscriptMessages(strings.NewReader(raw), fallback)
		require.NoError(t, err)
		assert.Empty(t, got, "thinking 不上传")
	})

	t.Run("行数上限防炸", func(t *testing.T) {
		raw := strings.Repeat(lineOf("user", "2026-12-13T01:00:00Z", "user", `"x"`)+"\n", 6000)
		got, err := parseTranscriptMessages(strings.NewReader(raw), fallback)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(got), maxTranscriptLines, "扫描行数不超过防炸上限")
	})
}
