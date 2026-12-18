// 历史回填的图片占位、超长行与工具结果对齐用例（票 54，spec 决策 63/64）：
// 占位 sid 取被读文件自己的键、line 取行自身 uuid（fork 复制的文件定位自
// 恰）、超限行折截断消息且后续照常、历史 tool_use 去参数、tool_result 票 48
// 口径。
package main

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parseAll 便捷包装。
func parseAll(t *testing.T, raw, sid string) []transcriptMessage {
	t.Helper()
	msgs, err := parseTranscriptMessages(strings.NewReader(raw), time.Time{}, sid)
	require.NoError(t, err)
	return msgs
}

// TestTranscriptImageLine_Placeholder 图片行折占位：sid 取入参（被读文件
// 的键）、line 取行自身 uuid、n 按文档序。
func TestTranscriptImageLine_Placeholder(t *testing.T) {
	png := pngBytes(t, 5, 7)
	line := transcriptImageLine(t, "file-sid", "11111111-2222-4333-8444-555555555555", "2026-12-17T01:00:00Z", png)
	msgs := parseAll(t, line, "file-sid")
	require.Len(t, msgs, 1, "成功的带图 tool_result：只有占位，无文本摘要")
	assert.Equal(t, "user", msgs[0].Role)
	assert.Equal(t, "image", msgs[0].ContentType)
	ph := placeholderOf(t, uploadMessage{ContentType: msgs[0].ContentType, Text: msgs[0].Text})
	assert.Equal(t, "file-sid", ph.SID, "sid 是被读文件自己的键（fork 后定位自恰）")
	assert.Equal(t, "11111111-2222-4333-8444-555555555555", ph.Line)
	assert.Equal(t, 0, ph.N)
	assert.Equal(t, 5, ph.W)
	assert.Equal(t, 7, ph.H)
}

// TestTranscriptImageLine_NoUUIDNoPlaceholder 行没有 uuid：无占位（定位不
// 可得），行内其它消息照常。
func TestTranscriptImageLine_NoUUIDNoPlaceholder(t *testing.T) {
	png := pngBytes(t, 2, 2)
	line := transcriptImageLine(t, "s", "", "2026-12-17T01:00:00Z", png)
	msgs := parseAll(t, line, "s")
	assert.Empty(t, msgs, "无 uuid 的图片行不上传占位")
}

// TestParseTranscriptMessages_ToolResultsAligned 决策 64：历史 tool_use 去
// 参数（与实时口径一致），成功 tool_result 不上传、失败只留“工具出错：”。
func TestParseTranscriptMessages_ToolResultsAligned(t *testing.T) {
	raw := strings.Join([]string{
		lineOf("assistant", "2026-12-13T01:00:10Z", "assistant",
			`[{"type":"tool_use","name":"Bash","input":{"command":"echo hi"}}]`),
		lineOf("user", "2026-12-13T01:00:20Z", "user",
			`[{"type":"tool_result","content":"line1\nline2"}]`),
		lineOf("user", "2026-12-13T01:00:30Z", "user",
			`[{"type":"tool_result","is_error":true,"content":"boom"}]`),
	}, "\n")
	got := parseAll(t, raw, "sid")
	require.Len(t, got, 2)
	assert.Equal(t, "调用工具 Bash", got[0].Text, "历史 tool_use 去参数（决策 64/票 48 口径）")
	assert.Equal(t, "assistant", got[0].Role)
	assert.Equal(t, "text", got[0].ContentType)
	assert.Equal(t, "工具出错：", got[1].Text, "失败只留固定文案")
	assert.Equal(t, "user", got[1].Role)
}

// TestParseTranscriptMessages_ImageLinePlaceholderInBatch 多行混合：占位与
// 文本消息共存，顺序保持。
func TestParseTranscriptMessages_ImageLinePlaceholderInBatch(t *testing.T) {
	png := pngBytes(t, 2, 2)
	raw := strings.Join([]string{
		lineOf("user", "2026-12-13T01:00:00Z", "user", `"问题"`),
		transcriptImageLine(t, "sid", "11111111-2222-4333-8444-555555555555", "2026-12-13T01:00:10Z", png),
		lineOf("assistant", "2026-12-13T01:00:20Z", "assistant", `[{"type":"text","text":"回答"}]`),
	}, "\n")
	got := parseAll(t, raw, "sid")
	require.Len(t, got, 3)
	assert.Equal(t, "问题", got[0].Text)
	assert.Equal(t, "image", got[1].ContentType, "占位按原顺序出现在批中")
	assert.Equal(t, "回答", got[2].Text)
}

// TestParseTranscriptMessages_OversizedLine_TruncatedAndContinues 超限行：
// 折截断消息（开头 + …），其后的消息照常回填，无错误。
func TestParseTranscriptMessages_OversizedLine_TruncatedAndContinues(t *testing.T) {
	// 需要可注入的上限：包内变量 seam。
	prev := transcriptMaxLineBytes
	transcriptMaxLineBytes = 1024
	t.Cleanup(func() { transcriptMaxLineBytes = prev })

	var b strings.Builder
	b.WriteString(`{"parentUuid":null,"type":"user","message":{"role":"user","content":[{"type":"text","text":"`)
	b.WriteString(strings.Repeat("超", 700))
	b.WriteString(`"}]},"uuid":"big-1","timestamp":"2026-12-13T01:00:00Z"}` + "\n")
	b.WriteString(lineOf("assistant", "2026-12-13T01:00:10Z", "assistant", `[{"type":"text","text":"后面的照常"}]`) + "\n")

	got, err := parseTranscriptMessages(strings.NewReader(b.String()), time.Time{}, "sid")
	require.NoError(t, err)
	require.Len(t, got, 2, "超限行折截断消息，其后照常")
	assert.Equal(t, "user", got[0].Role)
	runes := []rune(got[0].Text)
	require.Len(t, runes, 201, "开头 200 字 + …")
	assert.True(t, strings.HasSuffix(got[0].Text, "…"))
	assert.Equal(t, "后面的照常", got[1].Text)
}

// TestParseTranscriptMessages_OversizedImageLine_FixedText 带图超限行折固
// 定文案（票 54 评论 2）。
func TestParseTranscriptMessages_OversizedImageLine_FixedText(t *testing.T) {
	prev := transcriptMaxLineBytes
	transcriptMaxLineBytes = 512
	t.Cleanup(func() { transcriptMaxLineBytes = prev })

	png := pngBytes(t, 2, 2)
	line := transcriptImageLine(t, "sid", "img-big", "2026-12-13T01:00:00Z", png)
	// 图小不会超限：手拼一条真超限的带图行。
	huge := `{"parentUuid":null,"type":"user","message":{"role":"user","content":[` +
		`{"type":"tool_result","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` +
		strings.Repeat("A", 2000) + `"}]}]},"uuid":"img-big","timestamp":"2026-12-13T01:00:00Z"}`
	_ = line
	got, err := parseTranscriptMessages(strings.NewReader(huge+"\n"+lineOf("user", "2026-12-13T01:00:10Z", "user", `"尾行"`)+"\n"), time.Time{}, "sid")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "（一张过大的图片，网页不显示）", got[0].Text)
	assert.Equal(t, "尾行", got[1].Text)
}

// TestParseTranscriptMessages_PlaceholderSkipsWithoutSid sid 为空（监视器
// 纯文本用途）：无占位，其余消息照常。
func TestParseTranscriptMessages_PlaceholderSkipsWithoutSid(t *testing.T) {
	png := pngBytes(t, 2, 2)
	raw := strings.Join([]string{
		transcriptImageLine(t, "s", "11111111-2222-4333-8444-555555555555", "2026-12-13T01:00:10Z", png),
		lineOf("user", "2026-12-13T01:00:20Z", "user", `"文本"`),
	}, "\n")
	got := parseAll(t, raw, "")
	require.Len(t, got, 1)
	assert.Equal(t, "文本", got[0].Text)
}
