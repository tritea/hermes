// 接管/续开的历史回填用例（票 20，spec 决策 32，BDD）：resume 带
// import_history 时代理读本机 transcript 回填上传（原顺序、原时间戳）、
// 回填窗口内的重复 replay 丢弃、真实新消息的回显放行并解除窗口、fork 用
// 源 transcript 回填、transcript 缺失只记日志不拖垮续开。跑假 claude
// （claudefake），transcript 种在注入的 projectsRoot 里。
package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// seedTranscript 在 projectsRoot 的编码目录下种一份 transcript，返回路径。
// mtime 一并钉到内容里的历史时刻附近（票 22 起）：刚写入的文件会被接管
// 活跃守卫判为“本机仍在跑”而拒绝续开——回填用例模拟的是“历史早已写完”
// 的接管，不是并发写中的会话，夹具必须如实。
func seedTranscript(t *testing.T, m *SessionManager, folder, sid, content string) string {
	t.Helper()
	dir := filepath.Join(m.cfg.ProjectsRoot, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, sid+".jsonl")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	old := time.Date(2026, 12, 13, 1, 1, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(path, old, old))
	return path
}

// histTranscript 是测试用的最小 transcript：user 提问 → assistant tool_use
// → tool_result → assistant 回答（覆盖四类折算规则与时间戳保留）。
const histTranscript = `{"type":"user","timestamp":"2026-12-13T01:00:00Z","message":{"role":"user","content":"历史问题"}}` + "\n" +
	`{"type":"assistant","timestamp":"2026-12-13T01:00:10Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"内部推理"},{"type":"tool_use","name":"Bash","input":{"command":"echo hi"}}]}}` + "\n" +
	`{"type":"user","timestamp":"2026-12-13T01:00:20Z","message":{"role":"user","content":[{"type":"tool_result","content":"line1\nline2"}]}}` + "\n" +
	`{"type":"assistant","timestamp":"2026-12-13T01:00:30Z","message":{"role":"assistant","content":[{"type":"text","text":"历史回答"}]}}` + "\n"

// appendsOf 取快照里全部 messages.append 帧的消息。
func appendsOf(frames []agentserver.Frame) []agentserver.IncomingMessage {
	var out []agentserver.IncomingMessage
	for _, f := range frames {
		if f.Type == agentserver.FrameMessagesAppend {
			out = append(out, f.Messages...)
		}
	}
	return out
}

// 历史回填主链路：resume 带 import_history → transcript 历史按原顺序原时
// 间戳回填 → 窗口内与回填重复的 replay 丢弃 → 真实新消息的回显放行并解
// 除窗口 → 后续轮次照常上传。
func TestSessionResume_BackfillsHistoryAndSuppressesDupReplay(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_REPLAY_HIST", "历史问题")
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	seedTranscript(t, m, folder, "hist-sid", histTranscript)

	// 带首条消息续开：claudefake 依序发 init → replay(历史问题) → 回显(新消息)
	// → assistant → result。
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-h",
		ClaudeSessionID: "hist-sid", Cwd: folder, ImportHistory: true, Text: "新消息",
	})

	// 帧序：spawning → 回填批量 → running(init) → 新消息回显批量 → 轮批量
	// → idle。与回填重复的 replay 不产生帧（被丢弃）。
	frames := up.awaitFrames(t, 6)
	// 帧序：spawning 状态 → 回填批量 → running 状态 → 新消息回显批量 → …
	assert.Equal(t, agentserver.FrameSessionState, frames[0].Type)
	require.Equal(t, agentserver.FrameMessagesAppend, frames[1].Type, "回填先于一切事件上传")
	assert.Equal(t, "row-h", frames[1].ClaudeSessionID, "回填挂目标行 ID（票 01 契约）")

	// 回填内容：原顺序、原时间戳、折算规则与实况同一套。
	require.Len(t, frames[1].Messages, 4)
	backfill := frames[1].Messages
	assert.Equal(t, "user", backfill[0].Role)
	assert.Equal(t, "历史问题", backfill[0].Text)
	assert.Equal(t, "2026-12-13T01:00:00Z", backfill[0].CreatedAt, "时间戳用 transcript 原值")
	assert.Equal(t, "assistant", backfill[1].Role)
	assert.Equal(t, "调用工具 Bash：command=echo hi", backfill[1].Text, "tool_use 折摘要行")
	assert.Equal(t, "2026-12-13T01:00:10Z", backfill[1].CreatedAt)
	assert.Equal(t, "user", backfill[2].Role)
	assert.Equal(t, "工具结果：line1 line2", backfill[2].Text, "tool_result 折一行摘要")
	assert.Equal(t, "assistant", backfill[3].Role)
	assert.Equal(t, "历史回答", backfill[3].Text)
	assert.Equal(t, "2026-12-13T01:00:30Z", backfill[3].CreatedAt)
	// thinking 不在回填里。
	for _, msg := range backfill {
		assert.NotContains(t, msg.Text, "内部推理", "thinking 不上传")
	}

	// 回显窗口：claudefake 的 replay(历史问题) 与回填重复 → 不出现在任何
	// 上传帧；echo(新消息) 不在回填集合 → 放行（且解除窗口）。
	require.Eventually(t, func() bool {
		uploaded := appendsOf(up.snapshot())
		for _, msg := range uploaded {
			if msg.Role == "assistant" && msg.Text == "PONG" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "整轮应跑完")
	uploaded := appendsOf(up.snapshot())
	histDups := 0
	for _, msg := range uploaded {
		if msg.Role == "user" && msg.Text == "历史问题" && msg.CreatedAt != "2026-12-13T01:00:00Z" {
			histDups++
		}
	}
	assert.Zero(t, histDups, "与回填重复的 replay 被丢弃（不重复上传）")
	liveEcho := false
	for _, msg := range uploaded {
		if msg.Role == "user" && msg.Text == "新消息" {
			liveEcho = true
		}
	}
	assert.True(t, liveEcho, "真实新消息的回显放行")
}

// fork 场景（票 20 验收：fork 会话同样回填）：帧带源会话键，源 transcript
// 与分叉出的新 transcript 内容相同——spawn 时读源键的文件即可回填，不等
// init 的新键。
func TestSessionResume_ForkBackfillsFromSourceTranscript(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	seedTranscript(t, m, folder, "source-sid", histTranscript)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-fork",
		ClaudeSessionID: "source-sid", Cwd: folder, Fork: true, ImportHistory: true, Text: "分叉首条",
	})

	frames := up.awaitFrames(t, 2)
	require.Equal(t, agentserver.FrameMessagesAppend, frames[1].Type, "fork 也按源 transcript 回填")
	require.NotEmpty(t, frames[1].Messages)
	assert.Equal(t, "历史问题", frames[1].Messages[0].Text)
}

// transcript 缺失：回填跳过（只记日志），续开本身不受影响——真实回显照常
// 上传，不设抑制窗口。
func TestSessionResume_MissingTranscriptSkipsBackfill(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-none",
		ClaudeSessionID: "ghost-sid", Cwd: folder, ImportHistory: true, Text: "第一条",
	})

	// spawning 状态之后没有回填帧（文件不存在）：上传的只有真实轮次的三
	// 条（回显、PONG、result 摘要）——回填若发生会多出 4 条历史。
	require.Eventually(t, func() bool {
		return len(appendsOf(up.snapshot())) >= 3
	}, 5*time.Second, 10*time.Millisecond, "整轮应跑完")
	assert.Len(t, appendsOf(up.snapshot()), 3, "无 transcript 时不回填，只有真实轮次消息")
}

// 幂等（代理侧兜底）：不带 import_history 的 resume（行已有消息的重复
// resume，服务器不再置位）不回填。
func TestSessionResume_WithoutImportFlagNoBackfill(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	seedTranscript(t, m, folder, "done-sid", histTranscript)

	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-done",
		ClaudeSessionID: "done-sid", Cwd: folder, Text: "继续",
	})

	frames := up.awaitFrames(t, 3)
	require.Equal(t, agentserver.FrameSessionState, frames[0].Type)
	assert.NotEqual(t, agentserver.FrameMessagesAppend, frames[1].Type, "无标记不回填（第二帧直接是真实活动）")
	for _, f := range frames {
		if f.Type == agentserver.FrameMessagesAppend {
			for _, msg := range f.Messages {
				assert.NotEqual(t, "历史问题", msg.Text, "重复 resume 不产生回填消息")
			}
		}
	}
}
