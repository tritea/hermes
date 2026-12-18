// 可续开扫描的超长行用例（票 54）：首行超限不再中断——跳过后仍能取到首条
// user 文本摘要，扫描不报错。
package main

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParseTranscriptMeta_SkipsOversizedLineAndContinues 超限行之后的首条
// user 文本仍成为摘要；超限行自身的时间戳（头部带 timestamp 时）仍生效。
func TestParseTranscriptMeta_SkipsOversizedLineAndContinues(t *testing.T) {
	prev := transcriptMaxLineBytes
	transcriptMaxLineBytes = 512
	t.Cleanup(func() { transcriptMaxLineBytes = prev })

	var b strings.Builder
	b.WriteString(`{"parentUuid":null,"type":"user","timestamp":"2026-12-13T01:00:00Z","message":{"role":"user","content":[{"type":"text","text":"`)
	b.WriteString(strings.Repeat("长", 800))
	b.WriteString(`"}]},"uuid":"big"}` + "\n")
	b.WriteString(lineOf("user", "2026-12-13T02:00:00Z", "user", `"真正的问题"`))

	fallback := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	meta, err := parseTranscriptMeta(strings.NewReader(b.String()), fallback)
	require.NoError(t, err)
	assert.Equal(t, "真正的问题", meta.Summary, "超限行之后的 user 文本成为摘要")
	assert.True(t, meta.CreatedAt.Equal(time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)),
		"created_at 取首行 timestamp（超限行的头部仍可解析时）")
}

// TestParseTranscriptMeta_NormalFileUnchanged 无超限行的文件行为不变（回归）。
func TestParseTranscriptMeta_NormalFileUnchanged(t *testing.T) {
	raw := lineOf("user", "2026-12-13T05:00:00Z", "user", `"第一条"`) + "\n" +
		lineOf("assistant", "2026-12-13T05:00:10Z", "assistant", `[{"type":"text","text":"答"}]`)
	meta, err := parseTranscriptMeta(strings.NewReader(raw), time.Time{})
	require.NoError(t, err)
	assert.Equal(t, "第一条", meta.Summary)
}
