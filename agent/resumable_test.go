// 本地 transcript 扫描的纯函数用例（票 05b，TDD）：路径编码、jsonl 元数据
// 解析（首条 user 文本、时间回退、截断）与目录扫描（排序/上限/索引展示名）。
// 全程只在 t.TempDir 里读写，绝不碰真实 ~/.claude。
package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// EncodeProjectDir 与 research 的实测编码一致：目录路径里非字母数字一律换
// '-'（盘符的冒号与分隔符各换一个，所以 C:\ 变成 C--）。
func TestEncodeProjectDir(t *testing.T) {
	cases := []struct{ in, want string }{
		{`e:\Workspace\plugins\automail\hermes-spike`, `e--Workspace-plugins-automail-hermes-spike`},
		{`C:/work/demo`, `C--work-demo`},
		{`/home/alice/proj`, `-home-alice-proj`},
		{`C:\work\demo`, `C--work-demo`},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			assert.Equal(t, tc.want, encodeProjectDir(tc.in))
		})
	}
}

// 元数据解析：优先首行 timestamp，首行没有就用文件 mtime；summary 取首条
// user 文本（字符串或块数组两种形态都认），按 rune 截断约 120 字。
func TestParseTranscriptMeta(t *testing.T) {
	mtime := time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)

	t.Run("首行时间戳与字符串 content", func(t *testing.T) {
		content := `{"type":"user","timestamp":"2026-12-02T10:00:00Z","message":{"role":"user","content":"你好，世界"}}` + "\n"
		got, err := parseTranscriptMeta(strings.NewReader(content), mtime)
		require.NoError(t, err)
		assert.Equal(t, "你好，世界", got.Summary)
		assert.Equal(t, "2026-12-02T10:00:00Z", got.CreatedAt.UTC().Format(time.RFC3339))
	})

	t.Run("首行无时间戳回退 mtime 且跳过非 user 行", func(t *testing.T) {
		content := strings.Join([]string{
			`{"type":"queue-operation"}`,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"助手先说话"}]}}`,
			`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"第一条用户文本"}]}}`,
		}, "\n")
		got, err := parseTranscriptMeta(strings.NewReader(content), mtime)
		require.NoError(t, err)
		assert.Equal(t, "第一条用户文本", got.Summary)
		assert.Equal(t, mtime, got.CreatedAt, "首行没有 timestamp → 回退文件 mtime")
	})

	t.Run("摘要按 rune 截断", func(t *testing.T) {
		long := strings.Repeat("长", 200)
		content := `{"type":"user","message":{"role":"user","content":"` + long + `"}}`
		got, err := parseTranscriptMeta(strings.NewReader(content), mtime)
		require.NoError(t, err)
		assert.LessOrEqual(t, len([]rune(got.Summary)), 121, "截断后约 120 字（含省略号）")
		assert.True(t, strings.HasSuffix(got.Summary, "…"))
	})

	t.Run("读取错误保留已解析元数据并返回错误", func(t *testing.T) {
		// 首行是合法 JSON（带 timestamp）但不含 user 文本；下一次 Scan 从
		// reader 收到错误。已解析到的 created_at 必须保留。
		reader := &errorAfterReader{
			data: []byte(`{"type":"queue-operation","timestamp":"2026-12-02T10:00:00Z"}` + "\n"),
			err:  errors.New("boom"),
		}
		got, err := parseTranscriptMeta(reader, mtime)
		require.Error(t, err, "读错误不能静默吞掉")
		assert.Equal(t, "2026-12-02T10:00:00Z", got.CreatedAt.UTC().Format(time.RFC3339),
			"已解析到的 created_at 保留")
		assert.Empty(t, got.Summary)
	})
}

// errorAfterReader 先返回一段数据，之后的 Read 返回固定错误：模拟底层
// 读失败（bufio.Scanner 的 Err() 会把它带出来）。
type errorAfterReader struct {
	data []byte
	err  error
	done bool
}

func (r *errorAfterReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	return copy(p, r.data), nil
}

// 扫描目录：只读 *.jsonl；按 created_at 倒序；sessions-index.json 的展示名
// 能用就用；读不了的文件跳过不整体失败。
func TestScanResumables(t *testing.T) {
	root := t.TempDir()
	folder := `C:/work/demo`
	dir := filepath.Join(root, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))

	write := func(name, content string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	}
	write("sid-old.jsonl", `{"type":"user","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"旧会话"}}`+"\n")
	write("sid-new.jsonl", `{"type":"user","timestamp":"2026-12-03T10:00:00Z","message":{"role":"user","content":"新会话"}}`+"\n")
	write("notes.txt", "不是 transcript")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sessions-index.json"), []byte(
		`{"entries":[{"sessionId":"sid-old","summary":"索引展示名"}]}`), 0o644))

	got := scanResumables(root, folder, testLogger(t))
	require.Len(t, got, 2, "只扫描 *.jsonl，忽略 notes.txt")
	assert.Equal(t, "sid-new", got[0].SessionID, "按 created_at 倒序")
	assert.Equal(t, "sid-old", got[1].SessionID)
	assert.Equal(t, "新会话", got[0].Summary)
	assert.Equal(t, "索引展示名", got[1].DisplayName, "sessions-index.json 的低成本展示名")
	assert.Equal(t, folder, got[0].Folder)
	assert.Equal(t, "2026-12-03T10:00:00Z", got[0].CreatedAt)
}

// 指令通道：resumable.query 经会话管理器扫描后回报 resumable.report
// （request_id 原样带回；扫描根是注入的临时目录）。
func TestSessionManager_ResumableQueryReportsScannedTranscripts(t *testing.T) {
	m, up := newTestManager(t, nil)
	folder := startOf(m)
	dir := filepath.Join(m.projectsRoot, encodeProjectDir(folder))
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sid-1.jsonl"), []byte(
		`{"type":"user","timestamp":"2026-12-03T10:00:00Z","message":{"role":"user","content":"本地会话"}}`+"\n"), 0o644))

	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameResumableQuery, RequestID: "req-1", Folder: folder})
	frames := up.awaitFrames(t, 1)
	require.Equal(t, agentserver.FrameResumableReport, frames[0].Type)
	assert.Equal(t, "req-1", frames[0].RequestID)
	assert.Equal(t, folder, frames[0].Folder)
	require.Len(t, frames[0].Resumables, 1)
	assert.Equal(t, "sid-1", frames[0].Resumables[0].SessionID)
	assert.Equal(t, "本地会话", frames[0].Resumables[0].Summary)
}

// 白名单外目录：服务器本该已挡，本地再验一次——只记日志丢弃，不回报。
func TestSessionManager_ResumableQueryOutsideWhitelistDropped(t *testing.T) {
	m, up := newTestManager(t, nil)
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameResumableQuery, RequestID: "req-bad", Folder: `D:/nope`})
	time.Sleep(100 * time.Millisecond)
	assert.Empty(t, up.snapshot(), "白名单外目录不产生回报")
}
