// 会话层的实时图片用例（票 54，plan A13）：跑假 claude 子进程——tool_result
// 带图折一条 content_type=image 占位（sid/line 正确、无图片字节），占位随
// 后能按定位从记录文件取回原字节；超限行之后权限请求仍能转发、超限行 uuid
// 仍登记。图片测试内生成。
package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// imageMessagesOf 取快照里 content_type=image 的上传消息。
func imageMessagesOf(frames []agentserver.Frame) []agentserver.IncomingMessage {
	var out []agentserver.IncomingMessage
	seen := make(map[string]bool)
	for _, f := range frames {
		if f.Type != agentserver.FrameMessagesAppend {
			continue
		}
		for _, msg := range f.Messages {
			// 票 64：同一行内容会经两条路径上传（起进程时的尾部同步与实时
			// 事件），uuid 相同；服务器按（对话、uuid）去重只留一条，这里照
			// 同一规则计数。
			if msg.ContentType != "image" || seen[msg.UUID] {
				continue
			}
			seen[msg.UUID] = true
			out = append(out, msg)
		}
	}
	return out
}

// TestSession_ToolResultImage_UploadsPlaceholderAndServesFetch 全链路：假
// claude 的 tool_result 带图 → 占位上传（无图片字节）→ 按占位定位取回原图
// 字节（取图只依赖 cwd+记录文件，代理重启后同样成立）。
func TestSession_ToolResultImage_UploadsPlaceholderAndServesFetch(t *testing.T) {
	png := pngBytes(t, 24, 32)
	imgPath := filepath.Join(t.TempDir(), "shot.png")
	require.NoError(t, os.WriteFile(imgPath, png, 0o644))

	const lineUUID = "11111111-1111-4111-8111-111111111111"
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Read")
	t.Setenv("FAKE_CLAUDE_TOOL_IMAGE", imgPath)
	t.Setenv("FAKE_CLAUDE_UUID", lineUUID)

	m, up := newRelayManager(t, func(frame agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{
			Type:         agentserver.FramePermissionDecision,
			SessionRowID: frame.SessionRowID,
			ToolUseID:    frame.ToolUseID,
			Decision:     agentserver.PermissionDecisionAllow,
			UpdatedInput: frame.ToolInput,
		}
	})
	folder := startOf(m)
	const sid = "img-sess-sid"
	// 预置记录文件：含同一 uuid 的图片行（占位定位指向它；mtime 钉旧，接管
	// 守卫与监视器基线都不受影响）。
	seedImageTranscript(t, m, folder, sid, lineUUID, png)

	startSession(t, m, folder, "row-img", sid, "看一眼截图")

	frames := awaitState(t, up, agentserver.SessionStateIdle)
	placeholders := imageMessagesOf(frames)
	require.Len(t, placeholders, 1, "恰好一条 image 占位")
	var ph imagePlaceholderView
	require.NoError(t, json.Unmarshal([]byte(placeholders[0].Text), &ph))
	assert.Equal(t, sid, ph.SID)
	assert.Equal(t, lineUUID, ph.Line)
	assert.Equal(t, 0, ph.N)
	assert.Equal(t, 24, ph.W)
	assert.Equal(t, 32, ph.H)
	assert.Equal(t, len(png), ph.Bytes)
	assert.NotContains(t, placeholders[0].Text, base64.StdEncoding.EncodeToString(png)[:32],
		"占位里没有任何图片数据")
	// 助手正文与轮次结束行照旧。
	texts := uploadedTexts(frames)
	assert.Contains(t, texts, "PERM_ALLOWED")
	require.NotEmpty(t, texts)
	assert.True(t, strings.HasPrefix(texts[len(texts)-1], "本轮结束（"), "轮次结束行照旧")

	// 按占位定位取原图（分块直写的编排已在 imagefetch_test 覆盖，这里对拍
	// 定位与字节一致性——只依赖 cwd+记录文件，代理重启后同样成立）。
	img, code := m.locateTranscriptImage(folder, sid, "", lineUUID, 0)
	require.Empty(t, code, "按占位定位应命中")
	assert.Equal(t, png, img.data, "取回的字节与写入记录的逐位一致")
	assert.Equal(t, "image/png", img.mediaType)
}

// TestSession_OversizedStdoutLine_PermissionStillForwarded stdout 出现超限
// 行：读取继续，之后的权限请求仍能转发；超限行折截断消息且 uuid 登记。
func TestSession_OversizedStdoutLine_PermissionStillForwarded(t *testing.T) {
	prev := liveMaxLineBytes
	liveMaxLineBytes = 4 << 10
	t.Cleanup(func() { liveMaxLineBytes = prev })

	const bigUUID = "22222222-2222-4222-8222-222222222222"
	t.Setenv("FAKE_CLAUDE_PERMISSIONS", "1")
	t.Setenv("FAKE_CLAUDE_TOOL", "Bash")
	t.Setenv("FAKE_CLAUDE_LONG_LINE_BYTES", "20000") // 远超收窄后的 4KiB 上限
	t.Setenv("FAKE_CLAUDE_UUID", bigUUID)

	m, up := newRelayManager(t, func(frame agentserver.Frame) agentserver.Frame {
		return agentserver.Frame{
			Type:         agentserver.FramePermissionDecision,
			SessionRowID: frame.SessionRowID,
			ToolUseID:    frame.ToolUseID,
			Decision:     agentserver.PermissionDecisionAllow,
			UpdatedInput: frame.ToolInput,
		}
	})
	folder := startOf(m)
	startSession(t, m, folder, "row-big", "big-sess-sid", "跑一条长输出命令")

	frames := awaitState(t, up, agentserver.SessionStateIdle)
	// 权限请求照常转发（超限行没有让读取停摆）。
	require.NotNil(t, permissionAskOf(frames), "超限行之后的权限请求仍能转发")
	assert.Contains(t, uploadedTexts(frames), "PERM_ALLOWED", "allow 后整轮照常走完")

	// 超限行折一条截断消息（text 块字面量的前 200 字 + …）。
	var truncated []string
	for _, msg := range appendsOf(up.snapshot()) {
		runes := []rune(msg.Text)
		if len(runes) == 201 && strings.HasSuffix(msg.Text, "…") {
			truncated = append(truncated, msg.Text)
		}
	}
	require.Len(t, truncated, 1, "超限行折一条“开头 200 字 + …”的消息")

	// 超限行的 uuid 已登记（监视器不会把它误判成本机窗口写入）。
	m.mu.Lock()
	sess := m.sessions["row-big"]
	registered := sess != nil && sess.known[bigUUID]
	m.mu.Unlock()
	assert.True(t, registered, "line_skipped 事件的 uuid 应进 known 集合")
}
