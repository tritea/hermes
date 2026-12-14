// transcript 监视的用例（票 33，spec 决策 41，BDD）：接管后旧的本机窗口若
// 再写同一 transcript，代理轮询发现“不属于自己子进程的外部追加”，按票 20
// 的解析规则上传（role 随行、origin=local_window），一次会话只插一条分叉提
// 示；自己子进程产出的行绝不误报。合成 transcript 表驱动：测试直接向注入
// 的 projectsRoot 里的 jsonl 追加行，跑真实轮询协程（间隔缩短），假 claude
// 依 FAKE_CLAUDE_UUID 在 stdout 事件带 uuid（research §2：公共字段），走
// handleEvent 的真实注册路径。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// watchSID 是监视用例的固定会话键；ownUUID 是“自己子进程”的固定行 uuid
// （真实 CLI 里 transcript 行与 stdout 事件共用同一 uuid，2026-12-14 实测）。
const (
	watchSID = "watch-sid"
	ownUUID  = "11111111-1111-4111-8111-111111111111"
)

// watchInterval/watchGrace 是用例的轮询参数：真实默认（5s/300ms）在测试里
// 等不起，经 SessionConfig 测试缝收窄。
const (
	watchInterval = 15 * time.Millisecond
	watchGrace    = 5 * time.Millisecond
)

// newWatchManager 构造带监视的会话管理器：轮询间隔与竞态宽限收窄到测试量
// 级，行为开关交给各用例的 t.Setenv。
func newWatchManager(t *testing.T, mutate func(*SessionConfig)) (*SessionManager, *fakeUpstream) {
	t.Helper()
	return newTestManager(t, func(c *SessionConfig) {
		c.Security.TranscriptWatchInterval = watchInterval
		c.WatchForeignGrace = watchGrace
		if mutate != nil {
			mutate(c)
		}
	})
}

// transcriptLineOf 把一行合成 transcript 折成可断言的键值视图。
type transcriptLineOf map[string]any

// userLine 构造一条外部 user 文本行（content 为字符串形态，transcript 两种
// 形态之一）。
func userLine(sid, uuid, ts, text string) string {
	return fmt.Sprintf(`{"type":"user","sessionId":%q,"uuid":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`,
		sid, uuid, ts, text)
}

// assistantLine 构造一条外部 assistant 行：content 是块数组，随块参数决定
// 带 thinking（不上传）与 text（上传）。
func assistantLine(sid, uuid, ts, thinking, text string) string {
	blocks := []map[string]any{}
	if thinking != "" {
		blocks = append(blocks, map[string]any{"type": "thinking", "thinking": thinking})
	}
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	raw, err := json.Marshal(map[string]any{
		"type": "assistant", "sessionId": sid, "uuid": uuid, "timestamp": ts,
		"message": map[string]any{"role": "assistant", "content": blocks},
	})
	if err != nil {
		return ""
	}
	return string(raw)
}

// appendLines 向会话的 transcript 追加若干整行（模拟另一个进程的追加写：
// O_APPEND 打开、写完即关，不碰代理的状态）。目录与文件不存在就创建（真实
// 场景里旧窗口的写入也可能早于代理对文件的首次可见）。
func appendLines(t *testing.T, m *SessionManager, folder, sid string, lines ...string) {
	t.Helper()
	path := m.transcriptPath(folder, sid)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	for _, line := range lines {
		_, err = fmt.Fprintln(f, line)
		require.NoError(t, err)
	}
	require.NoError(t, f.Close())
}

// foreignUploads 取快照里带 origin=local_window 的上传消息。
func foreignUploads(frames []agentserver.Frame) []agentserver.IncomingMessage {
	var out []agentserver.IncomingMessage
	for _, f := range frames {
		if f.Type != agentserver.FrameMessagesAppend {
			continue
		}
		for _, msg := range f.Messages {
			if msg.Origin == agentserver.MessageOriginLocalWindow {
				out = append(out, msg)
			}
		}
	}
	return out
}

// readAuditEntries 读审计文件里的完整条目（测试辅助；watch.foreign_write 断
// 言用）。
func readAuditEntries(t *testing.T, path string) []AuditEntry {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []AuditEntry
	for _, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		var e AuditEntry
		require.NoError(t, json.Unmarshal([]byte(line), &e), "审计文件必须一直是合法 JSONL")
		out = append(out, e)
	}
	return out
}

// systemNotes 取快照里的分叉提示（role=system 且是监视器的文案——轮边界的
// result 摘要也是 role=system，按文本区分，避免把正常轮次提示算进来）。
func systemNotes(frames []agentserver.Frame) []agentserver.IncomingMessage {
	var out []agentserver.IncomingMessage
	for _, f := range frames {
		if f.Type != agentserver.FrameMessagesAppend {
			continue
		}
		for _, msg := range f.Messages {
			if msg.Role == "system" && strings.Contains(msg.Text, "本机窗口在此对话被接管后仍有写入") {
				out = append(out, msg)
			}
		}
	}
	return out
}

// waitRoundFinished 等一轮跑完（assistant 的 PONG 上传）：此后自己子进程的
// 行 uuid 都已经过 handleEvent 注册。
func waitRoundFinished(t *testing.T, up *fakeUpstream) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, msg := range appendsOf(up.snapshot()) {
			if msg.Role == "assistant" && msg.Text == "PONG" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "整轮应跑完")
}

// TestWatch_ForeignWritesUploadedWithOrigin 主链路（票 33 验收 1）：接管后
// 旧窗口追加 2 条 user 文本 + 1 条 assistant 文本 → 全部上传、role 随行、
// 带 origin=local_window、原 timestamp；thinking 不上传；分叉提示只出现一
// 次；每批次落一条 watch.foreign_write 审计；会话开始前的历史不上传。
func TestWatch_ForeignWritesUploadedWithOrigin(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := OpenAuditLog(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })
	m, up := newWatchManager(t, func(c *SessionConfig) { c.Audit = audit })
	folder := startOf(m)
	// 种一份“会话开始前就存在”的历史：监视从当前文件大小起读，历史不是外
	// 部写入（接管路径的回填语义已在票 20 覆盖）。结尾留换行：后续追加从
	// 整行边界开始（真实 transcript 每行都以换行收尾）。
	seedTranscript(t, m, folder, watchSID,
		userLine(watchSID, "hist-uuid-1", "2026-12-13T01:00:00Z", "接管前的历史")+"\n")
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-w",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	// 旧窗口追加：2 条 user 文本 + 1 条 assistant（thinking+text，thinking 不
	// 上传）。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-u1", "2026-12-14T10:00:00Z", "外来问题一"),
		userLine(watchSID, "foreign-u2", "2026-12-14T10:00:05Z", "外来问题二"),
		assistantLine(watchSID, "foreign-a1", "2026-12-14T10:00:10Z", "内部推理不上传", "外来回答"),
	)
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 3
	}, 5*time.Second, 10*time.Millisecond, "外部行应在轮询间隔内上传")

	foreign := foreignUploads(up.snapshot())
	require.Len(t, foreign, 3)
	assert.Equal(t, "user", foreign[0].Role)
	assert.Equal(t, "外来问题一", foreign[0].Text)
	assert.Equal(t, "2026-12-14T10:00:00Z", foreign[0].CreatedAt, "时间戳用 transcript 原值")
	assert.Equal(t, "user", foreign[1].Role)
	assert.Equal(t, "外来问题二", foreign[1].Text)
	assert.Equal(t, "assistant", foreign[2].Role)
	assert.Equal(t, "外来回答", foreign[2].Text, "thinking 跳过，只上传文本")
	assert.Equal(t, agentserver.MessageOriginLocalWindow, foreign[0].Origin)
	assert.Equal(t, agentserver.MessageOriginLocalWindow, foreign[2].Origin)

	// 分叉提示恰好一条（首个外部批次插入一次），且历史不上传。
	notes := systemNotes(up.snapshot())
	var forkNotes []string
	for _, n := range notes {
		forkNotes = append(forkNotes, n.Text)
	}
	require.Len(t, forkNotes, 1, "分叉提示只插一条，实际：%v", forkNotes)
	assert.Contains(t, forkNotes[0], "本机窗口")
	assert.Contains(t, forkNotes[0], "分叉")
	for _, msg := range appendsOf(up.snapshot()) {
		assert.NotEqual(t, "接管前的历史", msg.Text, "会话开始前的历史不是外部写入")
		assert.NotContains(t, msg.Text, "内部推理", "thinking 不上传")
	}

	// 本地审计：每个外部批次一条 watch.foreign_write（行数 + 首行时间）。
	// 三行可能被轮询撞成多个批次（追加与轮询并发的如实结果），断言按“批次
	// 之和”计：条数合计 3、行 ID 正确、FirstAt 都落在三条时间戳之内。
	assertWatchAudit := func(total int) []AuditEntry {
		t.Helper()
		var entries []AuditEntry
		for _, e := range readAuditEntries(t, auditPath) {
			if e.Action == "watch.foreign_write" {
				entries = append(entries, e)
			}
		}
		sum := 0
		for _, e := range entries {
			assert.Equal(t, "row-w", e.SessionRowID)
			assert.NotEmpty(t, e.FirstAt, "首行时间应落审计")
			switch e.FirstAt {
			case "2026-12-14T10:00:00Z", "2026-12-14T10:00:05Z", "2026-12-14T10:00:10Z", "2026-12-14T10:01:00Z":
			default:
				t.Errorf("FirstAt 应取批内 transcript 时间戳，得到 %q", e.FirstAt)
			}
			sum += e.Count
		}
		assert.Zero(t, sum-total, "审计行数合计应等于已上传条数 %d，实际 %+v", total, entries)
		return entries
	}
	assertWatchAudit(3)

	// 后续外部批次只上传行，不重复提示；审计按批次续记。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-u3", "2026-12-14T10:01:00Z", "外来问题三"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 4
	}, 5*time.Second, 10*time.Millisecond)
	assert.Len(t, systemNotes(up.snapshot()), 1, "提示只插一次")
	require.Eventually(t, func() bool {
		entries := assertWatchAudit(4)
		return len(entries) >= 2 // 第二个批次再落一条（首个批次可能被撞成两批）
	}, 5*time.Second, 10*time.Millisecond, "第二个外部批次应再落一条审计")
}

// TestWatch_OwnProcessLinesNeverForeign 自己子进程的行绝不误报（验收 2，
// 合成 transcript 与事件流混合）：行 uuid 已经由 handleEvent 注册（stdout
// 事件与 transcript 行同 uuid，2026-12-14 实测），追加后不被判为外部行。
func TestWatch_OwnProcessLinesNeverForeign(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-own",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	// 用自己子进程的 uuid 追加 user/assistant 行（等价于“我们的 claude 写的
	// 行被排在监视器读到之后”的极端时序）。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, ownUUID, "2026-12-14T11:00:00Z", "自己产出的用户行"),
		assistantLine(watchSID, ownUUID, "2026-12-14T11:00:05Z", "", "自己产出的回答"),
	)
	time.Sleep(20 * watchInterval)
	assert.Empty(t, foreignUploads(up.snapshot()), "已知 uuid 的行不得判为外部行")

	// 监视器仍健康：随后到达的外部行照常上传。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "foreign-late", "2026-12-14T11:01:00Z", "后来的外部行"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond)
}

// TestWatch_PartialLineWaitsForCompletion 半行验收：追加不完整行不出错、
// 不上传半条；补全后的下一轮轮询整行上传恰好一次。
func TestWatch_PartialLineWaitsForCompletion(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-p",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	// 半行：无换行符的残缺 JSON。
	half := userLine(watchSID, "foreign-half", "2026-12-14T12:00:00Z", "半行消息")
	appendLinesRaw(t, m, folder, watchSID, half[:len(half)/2])
	time.Sleep(20 * watchInterval)
	assert.Empty(t, foreignUploads(up.snapshot()), "半行不得上传")

	// 补全（写出另一半和换行符）：整行在下一轮上传，恰好一次。
	appendLinesRaw(t, m, folder, watchSID, half[len(half)/2:]+"\n")
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond)
	assert.Len(t, foreignUploads(up.snapshot()), 1, "半行+补全只上传整行一次")
	assert.Equal(t, "半行消息", foreignUploads(up.snapshot())[0].Text)
}

// appendLinesRaw 追加任意字节（不补换行）：半行用例的写法。
func appendLinesRaw(t *testing.T, m *SessionManager, folder, sid, raw string) {
	t.Helper()
	path := m.transcriptPath(folder, sid)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	_, err = f.WriteString(raw)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

// TestWatch_SkipsCorruptAndForeignSessionLines 表驱动边界：损坏行跳过并计
// 数（不拖垮轮询）、sessionId 不匹配的行忽略、thinking-only 行不上传、
// 非 user/assistant 行（queue-operation 等）不上传。
func TestWatch_SkipsCorruptAndForeignSessionLines(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-skip",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	waitRoundFinished(t, up)

	// 外部进程一次性追加：损坏行 + 别的会话的行 + thinking-only + 内部行。
	appendLines(t, m, folder, watchSID,
		"{broken json", // 损坏行：跳过记日志
		userLine("other-session", "other-sess", "2026-12-14T13:00:00Z", "别的会话的行"), // sessionId 不匹配
		assistantLine(watchSID, "think-only", "2026-12-14T13:00:05Z", "只有内部推理", ""),
		`{"type":"queue-operation","sessionId":"`+watchSID+`","timestamp":"2026-12-14T13:00:06Z"}`,
	)
	time.Sleep(20 * watchInterval)
	assert.Empty(t, foreignUploads(up.snapshot()), "以上行都不该上传")

	// 轮询未被坏行拖垮：有效外部行照常上传。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "valid-after-bad", "2026-12-14T13:01:00Z", "坏行之后的有效行"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, "坏行之后的有效行", foreignUploads(up.snapshot())[0].Text)
}

// TestWatch_DisabledWhenIntervalNonPositive 轮询间隔可配、0/负数关闭（测试
// 逃生门）：不启动监视，外部行不上传。
func TestWatch_DisabledWhenIntervalNonPositive(t *testing.T) {
	for name, interval := range map[string]time.Duration{"zero": 0, "negative": -time.Second} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
			m, up := newTestManager(t, func(c *SessionConfig) {
				c.Security.TranscriptWatchInterval = interval
			})
			folder := startOf(m)
			m.HandleCommand(agentserver.Frame{
				Type: agentserver.FrameSessionResume, SessionRowID: "row-off",
				ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
			})
			waitRoundFinished(t, up)
			appendLines(t, m, folder, watchSID,
				userLine(watchSID, "foreign-off", "2026-12-14T14:00:00Z", "关闭后不该上传"))
			time.Sleep(20 * watchInterval)
			assert.Empty(t, foreignUploads(up.snapshot()), "interval=%v 时监视应关闭", interval)
		})
	}
}

// TestWatch_ContinuesAfterExitThenStops 进程退出后的收尾：宽限期内尾部写入
// 仍上传；宽限期过后停止轮询。
func TestWatch_ContinuesAfterExitThenStops(t *testing.T) {
	t.Setenv("FAKE_CLAUDE_UUID", ownUUID)
	t.Setenv("FAKE_CLAUDE_CRASH_MS", "80")
	const exitGrace = 600 * time.Millisecond
	m, up := newWatchManager(t, func(c *SessionConfig) { c.WatchExitGrace = exitGrace })
	folder := startOf(m)
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionResume, SessionRowID: "row-exit",
		ClaudeSessionID: watchSID, Cwd: folder, Text: "hi",
	})
	// 进程崩溃退出（行被删）：监视器进入宽限。
	require.Eventually(t, func() bool { return m.Count() == 0 }, 5*time.Second, 10*time.Millisecond)
	exitAt := time.Now()

	// 宽限期内追加：尾部写入仍上传。
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "tail-in-grace", "2026-12-14T15:00:00Z", "退出后的尾部写入"))
	require.Eventually(t, func() bool {
		return len(foreignUploads(up.snapshot())) >= 1
	}, 5*time.Second, 10*time.Millisecond, "宽限期内应继续上传")

	// 宽限期过后追加：不再上传。
	time.Sleep(time.Until(exitAt.Add(exitGrace + 300*time.Millisecond)))
	appendLines(t, m, folder, watchSID,
		userLine(watchSID, "tail-after-grace", "2026-12-14T15:01:00Z", "宽限后的写入"))
	time.Sleep(30 * watchInterval)
	for _, msg := range foreignUploads(up.snapshot()) {
		assert.NotEqual(t, "宽限后的写入", msg.Text, "宽限期后应停止轮询")
	}
}

// TestWatch_ForkSwitchesTranscriptAndSkipsExisting 分叉续开（白盒直连轮询，
// 不跑子进程）：会话键在 init 换新 → 监视器随之下一次轮询切到新 transcript，
// 首次见到新文件时把偏移重置到当前大小——分叉时点前的拷贝历史不是外部写
// 入；新文件里此后的外部行照常上传。
func TestWatch_ForkSwitchesTranscriptAndSkipsExisting(t *testing.T) {
	m, up := newWatchManager(t, nil)
	folder := startOf(m)
	// 源 transcript（当前监视目标）与新 transcript（分叉产物）：新文件带着
	// 拷贝历史落盘——真实 CLI 在 init 前就完成拷贝，监视器首见时重置偏移。
	seedTranscript(t, m, folder, "fork-src",
		userLine("fork-src", "src-hist", "2026-12-13T02:00:00Z", "分叉源历史")+"\n")
	sess := &managedSession{rowID: "row-fk", claudeSID: "fork-src", cwd: folder, known: map[string]bool{}}
	w := m.newWatcher(sess)
	w.pollOnce()
	// 分叉：init 发现新键（这里直接改会话键模拟 init 之后的会话状态）。
	seedTranscript(t, m, folder, "fork-new",
		userLine("fork-new", "src-hist", "2026-12-13T02:00:00Z", "分叉源历史")+"\n")
	m.mu.Lock()
	sess.claudeSID = "fork-new"
	m.mu.Unlock()
	w.pollOnce() // 切换路径：重置偏移，存量不读
	assert.Empty(t, foreignUploads(up.snapshot()), "首次见到新文件时的存量不是外部写入")

	// 新文件此后追加的外部行：切换后的增量照常上传。
	appendLines(t, m, folder, "fork-new",
		userLine("fork-new", "fk-foreign", "2026-12-14T16:00:00Z", "分叉文件的外部行"))
	w.pollOnce()
	require.Len(t, foreignUploads(up.snapshot()), 1)
	assert.Equal(t, "分叉文件的外部行", foreignUploads(up.snapshot())[0].Text)
}

// TestWatch_Table_LineIdentityAndSplit 纯函数表驱动：行身份（uuid 优先、缺
// uuid 用行哈希且跨轮询稳定）与整行/半行切分。
func TestWatch_Table_LineIdentityAndSplit(t *testing.T) {
	t.Run("identity prefers uuid", func(t *testing.T) {
		line := `{"type":"user","uuid":"u-1"}`
		assert.Equal(t, "u-1", watchLineIdentity(line, "u-1"))
	})
	t.Run("hash fallback is stable", func(t *testing.T) {
		line := `{"type":"user","sessionId":"s"}`
		assert.Equal(t, watchLineIdentity(line, ""), watchLineIdentity(line, ""))
		assert.NotEqual(t, watchLineIdentity(line, ""), watchLineIdentity(line+" ", ""))
		assert.NotEqual(t, watchLineIdentity(line, ""), line, "哈希身份不得与原文相同")
	})
	t.Run("split complete and partial", func(t *testing.T) {
		cases := []struct {
			name      string
			chunk     string
			wantLines []string
			wantRest  string
		}{
			{"empty", "", nil, ""},
			{"one complete", "{\"a\":1}\n", []string{"{\"a\":1}"}, ""},
			{"two complete", "{\"a\":1}\n{\"b\":2}\n", []string{"{\"a\":1}", "{\"b\":2}"}, ""},
			{"partial tail", "{\"a\":1}\n{\"b", []string{"{\"a\":1}"}, "{\"b"},
			{"no newline yet", "{\"a\"", nil, "{\"a\""},
			{"blank lines skipped", "\n\n{\"a\":1}\n\n", []string{"{\"a\":1}"}, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				lines, rest := splitTranscriptChunk(tc.chunk)
				assert.Equal(t, tc.wantLines, lines)
				assert.Equal(t, tc.wantRest, rest)
			})
		}
	})
}
