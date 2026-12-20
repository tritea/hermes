// 折算两路对齐的用例（票 64 §4 风险 2）：同一组内容块分别经实时折算
// （assistantMessages/userMessages）与记录折算（transcriptLineMessages），
// (role, content_type, text, uuid) 序列逐条相等——uuid 序号错位会让服务端
// 去重吞掉真消息或留下双份。表驱动覆盖：单 text、tool_use、tool_result 带
// 两张图 + 出错、空白 text 块（两边都不上传）。
package main

import (
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// zeroTime 是对齐用例的固定时刻（两路共用，不参与断言）。
var zeroTime = time.Time{}

// base64Of 折标准 base64。
func base64Of(t *testing.T, raw []byte) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(raw)
}

// foldLineUUID 是对齐用例的固定行 uuid（36 位——图片占位定位材料的契约）。
const foldLineUUID = "33333333-4444-4555-8666-777777777777"

// foldImgOf 折一个可定位的 imageBlock（真实 PNG，占位元数据可解）。
func foldImgOf(t *testing.T) imageBlock {
	t.Helper()
	raw := pngBytes(t, 6, 8)
	return imageBlock{MediaType: "image/png", Data: base64Of(t, raw)}
}

// TestFollowFold_LiveAndTranscriptAgree 主表：两路折算逐条相等。
func TestFollowFold_LiveAndTranscriptAgree(t *testing.T) {
	img := foldImgOf(t)
	toolResultRaw, err := json.Marshal([]map[string]any{
		{"type": "image", "source": map[string]any{"type": "base64", "media_type": img.MediaType, "data": img.Data}},
		{"type": "image", "source": map[string]any{"type": "base64", "media_type": img.MediaType, "data": img.Data}},
	})
	require.NoError(t, err)

	cases := []struct {
		name     string
		lineType string
		blocks   []claudeBlock
		content  []transcriptContent
	}{
		{
			name:     "single text",
			lineType: "user",
			blocks:   []claudeBlock{{Kind: "text", Text: "一个问题"}},
			content:  []transcriptContent{{Type: "text", Text: "一个问题"}},
		},
		{
			name:     "assistant text then tool_use",
			lineType: "assistant",
			blocks: []claudeBlock{
				{Kind: "text", Text: "先回答"},
				{Kind: "tool_use", ToolName: "Bash"},
			},
			content: []transcriptContent{
				{Type: "text", Text: "先回答"},
				{Type: "tool_use", Name: "Bash"},
			},
		},
		{
			name:     "tool_result with two images and error",
			lineType: "user",
			blocks: []claudeBlock{
				{Kind: "tool_result", IsError: true, Images: []imageBlock{img, img}},
			},
			content: []transcriptContent{
				{Type: "tool_result", IsError: true, Content: toolResultRaw},
			},
		},
		{
			name:     "blank text block folds nothing on both sides",
			lineType: "user",
			blocks:   []claudeBlock{{Kind: "text", Text: "   "}},
			content:  []transcriptContent{{Type: "text", Text: "   "}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := claudeEvent{Type: tc.lineType, UUID: foldLineUUID, SessionID: "fold-sid", Blocks: tc.blocks}
			live, _ := normalizeEvent(ev)
			transcript := transcriptLineMessages(tc.lineType, tc.content, zeroTime, foldLineUUID, "fold-sid")

			require.Len(t, live, len(transcript), "两路折出的条数应相等（空白块两边都不上传）")
			for i := range live {
				assert.Equal(t, live[i].Role, transcript[i].Role)
				assert.Equal(t, live[i].ContentType, transcript[i].ContentType)
				assert.Equal(t, live[i].Text, transcript[i].Text)
				assert.Equal(t, live[i].UUID, transcript[i].UUID, "uuid 序号逐条对齐（错位会被服务端去重吞掉真消息）")
			}
		})
	}

	// uuid 缺失（老版本 CLI）不带幂等键，两路同口径。
	ev := claudeEvent{Type: "user", Blocks: []claudeBlock{{Kind: "text", Text: "无 uuid"}}}
	live, _ := normalizeEvent(ev)
	require.Len(t, live, 1)
	assert.Empty(t, live[0].UUID)
	transcript := transcriptLineMessages("user", []transcriptContent{{Type: "text", Text: "无 uuid"}}, zeroTime, "", "fold-sid")
	require.Len(t, transcript, 1)
	assert.Empty(t, transcript[0].UUID)
}
