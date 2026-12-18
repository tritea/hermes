// 监视器的超长行与图片行用例（票 54）：超过半行缓冲上限的行进入丢弃模式
// （不产生消息、uuid 仍登记、之后的行照常解析）；未超限的超长行由 stdout
// 的 line_skipped 事件预先登记身份、不误判外部；带图的外部行上传占位（带
// origin=local_window）。白盒直连轮询，不跑子进程。
package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// watchTestSession 白盒构造一个受监视的会话。
func watchTestSession(t *testing.T, m *SessionManager, folder, sid string) *managedSession {
	t.Helper()
	return &managedSession{rowID: "row-watch-img", claudeSID: sid, cwd: folder, known: map[string]bool{}}
}

// TestWatch_OversizedLine_SkippedThenNextProcessed 超限行丢弃 + uuid 登记 +
// 之后的正常外部行照常上传。
func TestWatch_OversizedLine_SkippedThenNextProcessed(t *testing.T) {
	prev := watchPartialCap
	watchPartialCap = 512
	t.Cleanup(func() { watchPartialCap = prev })

	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	sess := watchTestSession(t, m, folder, watchSID)
	w := m.newWatcher(sess)
	w.pollOnce() // 基线偏移

	// 超限行（uuid 排在巨大正文之后——真实键序）+ 之后的正常外部行。
	big := `{"parentUuid":null,"type":"user","message":{"role":"user","content":[{"type":"text","text":"` +
		strings.Repeat("长", 600) + `"}]},"uuid":"oversize-w1","timestamp":"2026-12-17T01:00:00Z","sessionId":"` + watchSID + `"}`
	appendLines(t, m, folder, watchSID, big,
		userLine(watchSID, "after-w1", "2026-12-17T01:00:10Z", "超限之后的行"))
	w.pollOnce()
	w.pollOnce() // 丢弃模式的行在新字节轮次里收尾

	// 超限行：无消息上传，但 uuid 已登记（不误判本机窗口写入）。
	m.mu.Lock()
	registered := sess.known["oversize-w1"]
	m.mu.Unlock()
	assert.True(t, registered, "丢弃的超限行 uuid 应登记进 known")

	uploads := foreignUploads(up.snapshot())
	require.Len(t, uploads, 1, "只有超限之后的正常行上传")
	assert.Equal(t, "超限之后的行", uploads[0].Text)
	// 丢弃的超限行不产生消息（截断文案也不出现）；正常外部行是本会话首个
	// 外部批次，带一条分叉提示（每会话一次）。
	notes := 0
	for _, f := range up.snapshot() {
		if f.Type == agentserver.FrameMessagesAppend {
			for _, msg := range f.Messages {
				assert.NotContains(t, msg.Text, "长长长长", "超限行的正文不进对话时间线")
				assert.NotContains(t, msg.Text, oversizedImageText, "超限行不产截断消息")
				if msg.Text == watchNoteText {
					notes++
				}
			}
		}
	}
	assert.LessOrEqual(t, notes, 1, "分叉提示至多一条")
}

// TestWatch_OwnOversizedLineFromHeadUUID_NotForeign 自己子进程的超限行（未
// 超过半行缓冲上限、整行可解析）：stdout 的 line_skipped 事件已把 uuid 登记，
// 监视器读到同一行时不判外部、不上传、不提示分叉。
func TestWatch_OwnOversizedLineFromHeadUUID_NotForeign(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	sess := watchTestSession(t, m, folder, watchSID)
	w := m.newWatcher(sess)
	w.pollOnce()

	// 自己的超限行（未超半行缓冲）：uuid 已由 line_skipped 事件经 handleEvent
	// 登记（这里直接写 known 模拟该注册）。
	big := `{"parentUuid":null,"type":"user","message":{"role":"user","content":[{"type":"text","text":"` +
		strings.Repeat("大", 900) + `"}]},"uuid":"own-big","timestamp":"2026-12-17T01:00:00Z","sessionId":"` + watchSID + `"}`
	m.mu.Lock()
	sess.known["own-big"] = true
	m.mu.Unlock()
	appendLines(t, m, folder, watchSID, big)
	w.pollOnce()
	time.Sleep(2 * watchInterval)
	assert.Empty(t, foreignUploads(up.snapshot()), "自己的超限行不判外部、不上传")
}

// TestWatch_ForeignImageLine_PlaceholderWithOrigin 外部行带图：占位上传，
// sid 是轮询的目标文件键，origin=local_window。
func TestWatch_ForeignImageLine_PlaceholderWithOrigin(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	sess := watchTestSession(t, m, folder, watchSID)
	w := m.newWatcher(sess)
	w.pollOnce()

	png := pngBytes(t, 6, 8)
	appendLines(t, m, folder, watchSID, transcriptImageLine(t, watchSID, "11111111-2222-4333-8444-555555555555", "2026-12-17T01:00:00Z", png))
	w.pollOnce()

	uploads := foreignUploads(up.snapshot())
	require.Len(t, uploads, 1, "外部图片行折一条占位")
	assert.Equal(t, "image", uploads[0].ContentType)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, uploads[0].Origin)
	var ph imagePlaceholderView
	require.NoError(t, json.Unmarshal([]byte(uploads[0].Text), &ph))
	assert.Equal(t, watchSID, ph.SID, "占位 sid 是轮询的目标文件键")
	assert.Equal(t, "11111111-2222-4333-8444-555555555555", ph.Line)
	assert.Equal(t, 6, ph.W)
	assert.Equal(t, 8, ph.H)
}

// TestWatch_ForeignToolResultsAligned 外部行的历史口径（决策 64）：成功的工
// 具结果不上传、失败只留“工具出错：”、tool_use 去参数。
func TestWatch_ForeignToolResultsAligned(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	sess := watchTestSession(t, m, folder, watchSID)
	w := m.newWatcher(sess)
	w.pollOnce()

	appendLines(t, m, folder, watchSID,
		assistantLine(watchSID, "fa-1", "2026-12-17T01:00:00Z", "", ""),
	)
	// 外部 assistant 行（tool_use）：watch_test 的 assistantLine 不带 tool_use
	// ——手拼一行带 tool_use 的 assistant。
	toolUse := `{"type":"assistant","sessionId":"` + watchSID + `","uuid":"fa-tool","timestamp":"2026-12-17T01:00:05Z",` +
		`"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"echo hi"}}]}}`
	appendLines(t, m, folder, watchSID, toolUse,
		`{"type":"user","sessionId":"`+watchSID+`","uuid":"fr-ok","timestamp":"2026-12-17T01:00:10Z","message":{"role":"user","content":[{"type":"tool_result","content":"成功结果"}]}}`,
		`{"type":"user","sessionId":"`+watchSID+`","uuid":"fr-err","timestamp":"2026-12-17T01:00:20Z","message":{"role":"user","content":[{"type":"tool_result","is_error":true,"content":"炸了"}]}}`)
	w.pollOnce()

	var texts []string
	for _, msg := range foreignUploads(up.snapshot()) {
		texts = append(texts, msg.Text)
	}
	assert.Contains(t, texts, "调用工具 Bash", "tool_use 去参数")
	assert.Contains(t, texts, "工具出错：", "失败只留固定文案")
	for _, text := range texts {
		assert.NotContains(t, text, "工具结果：", "成功的工具结果不再上传")
		assert.NotContains(t, text, "成功结果", "工具结果内容不出代理")
	}
}
