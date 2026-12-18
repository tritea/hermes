// 实时路径的图片占位与超限行消息用例（票 54）：tool_result 带图折一条
// content_type=image placeholder（无任何图片字节）、多图序号、失败工具结果
// 仍按票 48 口径、line_skipped 折截断消息。
package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// placeholderOf 取上传消息里的占位 JSON 并解回视图。
func placeholderOf(t *testing.T, msg uploadMessage) imagePlaceholderView {
	t.Helper()
	require.Equal(t, "image", msg.ContentType)
	var ph imagePlaceholderView
	require.NoError(t, json.Unmarshal([]byte(msg.Text), &ph))
	return ph
}

// TestUserMessages_ToolResultWithImage_Placeholder tool_result 带一张图：
// 占位在前；成功的工具结果不上传文本（票 48）。
func TestUserMessages_ToolResultWithImage_Placeholder(t *testing.T) {
	png := pngBytes(t, 10, 20)
	pngB64 := base64.StdEncoding.EncodeToString(png)
	meta := imageMetaOf(imageBlock{MediaType: "image/png", Data: pngB64})
	ev := claudeEvent{
		Type:      "user",
		SessionID: "sid-live",
		UUID:      "11111111-2222-4333-8444-555555555555",
		Blocks: []claudeBlock{{
			Kind: "tool_result",
			Images: []imageBlock{
				{MediaType: "image/png", Data: pngB64},
			},
		}},
	}
	msgs := userMessages(ev)
	require.Len(t, msgs, 1, "成功的带图 tool_result：占位在前、无文本行")
	assert.Equal(t, "user", msgs[0].Role)
	ph := placeholderOf(t, msgs[0])
	assert.Equal(t, "sid-live", ph.SID)
	assert.Equal(t, "11111111-2222-4333-8444-555555555555", ph.Line)
	assert.Equal(t, 0, ph.N)
	assert.Equal(t, meta.Width, ph.W)
	assert.Equal(t, meta.Height, ph.H)
	assert.Equal(t, meta.Bytes, ph.Bytes)
	assert.Equal(t, meta.SHA256, ph.SHA256)
	assert.NotContains(t, msgs[0].Text, pngB64[:40], "占位里没有任何图片数据")
}

// TestUserMessages_TwoImagesNumberedInDocumentOrder 两张图（顶层 image 块 +
// tool_result 嵌套）：n 按文档顺序 0、1。
func TestUserMessages_TwoImagesNumberedInDocumentOrder(t *testing.T) {
	png := pngBytes(t, 2, 2)
	b64 := base64.StdEncoding.EncodeToString(png)
	ev := claudeEvent{
		Type:      "user",
		SessionID: "sid",
		UUID:      "11111111-2222-4333-8444-555555555555",
		Blocks: []claudeBlock{
			{Kind: "image", Image: &imageBlock{MediaType: "image/png", Data: b64}},
			{Kind: "tool_result", Images: []imageBlock{{MediaType: "image/png", Data: b64}}},
			{Kind: "tool_result", IsError: true},
		},
	}
	msgs := userMessages(ev)
	require.Len(t, msgs, 3, "两张占位 + 一条“工具出错：”")
	ph0 := placeholderOf(t, msgs[0])
	assert.Equal(t, 0, ph0.N, "顶层 image 块先计数")
	ph1 := placeholderOf(t, msgs[1])
	assert.Equal(t, 1, ph1.N, "tool_result 嵌套图片随后计数")
	assert.Equal(t, "工具出错：", msgs[2].Text)
}

// TestUserMessages_FailedToolResultWithImage 失败的带图 tool_result：
// 占位在前、“工具出错：”在后。
func TestUserMessages_FailedToolResultWithImage(t *testing.T) {
	png := pngBytes(t, 2, 2)
	b64 := base64.StdEncoding.EncodeToString(png)
	ev := claudeEvent{
		Type:      "user",
		SessionID: "sid",
		UUID:      "11111111-2222-4333-8444-555555555555",
		Blocks: []claudeBlock{{
			Kind:    "tool_result",
			IsError: true,
			Images:  []imageBlock{{MediaType: "image/png", Data: b64}},
		}},
	}
	msgs := userMessages(ev)
	require.Len(t, msgs, 2)
	ph := placeholderOf(t, msgs[0])
	assert.Equal(t, 0, ph.N)
	assert.Equal(t, "工具出错：", msgs[1].Text, "失败的工具结果只留固定文案")
}

// TestUserMessages_PlaceholderNeedsSidAndLine sid 或 line 缺失时不上传占位
// （定位缺一不可——占位指向不到的图在网页上也无法取）。
func TestUserMessages_PlaceholderNeedsSidAndLine(t *testing.T) {
	png := pngBytes(t, 2, 2)
	b64 := base64.StdEncoding.EncodeToString(png)
	base := claudeEvent{
		Type: "user",
		Blocks: []claudeBlock{{
			Kind:   "tool_result",
			Images: []imageBlock{{MediaType: "image/png", Data: b64}},
		}},
	}
	noSid, noLine := base, base
	noSid.SessionID = ""
	noLine.UUID = ""
	assert.Empty(t, userMessages(noSid), "sid 缺失：无占位")
	assert.Empty(t, userMessages(noLine), "line 缺失：无占位")
}

// TestUserMessages_BadLineUUIDSkipsPlaceholder 行 uuid 不合契约（非 36 位
// uuid）：跳过占位，同一事件里的其它消息照常（票 54 审查发现）。
func TestUserMessages_BadLineUUIDSkipsPlaceholder(t *testing.T) {
	png := pngBytes(t, 2, 2)
	b64 := base64.StdEncoding.EncodeToString(png)
	ev := claudeEvent{
		Type:      "user",
		SessionID: "sid",
		UUID:      "短-uuid",
		Blocks: []claudeBlock{{
			Kind:   "tool_result",
			Images: []imageBlock{{MediaType: "image/png", Data: b64}},
		}},
	}
	assert.Empty(t, userMessages(ev), "坏 uuid 的占位不出帧")
}

// TestNormalizeEvent_LineSkipped 超限行事件折截断消息：user/assistant 产
// “开头 + …”，其它类型不产消息；带图的头部折固定文案。
func TestNormalizeEvent_LineSkipped(t *testing.T) {
	head := func(body string) []byte {
		return []byte(`{"parentUuid":null,"isSidechain":false,"promptId":null,"type":"user","message":{"role":"user","content":[{"type":"text","text":"` + body + `"}]},"uuid":"u"`)
	}
	t.Run("user 文本行：开头 200 字加省略号", func(t *testing.T) {
		body := strings.Repeat("很", 300)
		msgs, _ := normalizeEvent(claudeEvent{Type: eventLineSkipped, Raw: head(body)})
		require.Len(t, msgs, 1)
		assert.Equal(t, "user", msgs[0].Role)
		assert.Equal(t, "text", msgs[0].ContentType)
		runes := []rune(msgs[0].Text)
		require.Len(t, runes, 201, "200 字 + …")
		assert.True(t, strings.HasSuffix(msgs[0].Text, "…"))
		assert.True(t, strings.HasPrefix(msgs[0].Text, strings.Repeat("很", 200)))
	})

	t.Run("带图的超限行折固定文案（无文本字面量）", func(t *testing.T) {
		imageHead := []byte(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + strings.Repeat("A", 9000) + `"}]}` +
			`]},"uuid":"u"}`)
		msgs, _ := normalizeEvent(claudeEvent{Type: eventLineSkipped, Raw: imageHead})
		require.Len(t, msgs, 1)
		assert.Equal(t, "（一张过大的图片，网页不显示）", msgs[0].Text)
		assert.Equal(t, "user", msgs[0].Role)
	})

	t.Run("非 user/assistant 行不产消息", func(t *testing.T) {
		msgs, _ := normalizeEvent(claudeEvent{Type: eventLineSkipped, Raw: []byte(`{"type":"summary","summary":"x"}`)})
		assert.Empty(t, msgs)
	})

}
