// 取图编排的用例（票 54，plan A10）：策略门逐道校验（每条拒绝一个用例）、
// 定位矩阵（文件/行/块缺失、sha256 一致性、alt 兜底）、分块形态（原始
// 1.5MiB、块内独立补齐）、窗口流控、SendLive 失败即停、cancel 生效、预览
// 与原图变体、审计。图片全部测试内生成（不碰真实截图），transcript 种在注
// 入的 projectsRoot。
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// fakeLive 是带直写记录的假上游：SendLive 记帧（可注入错误），排队能力复
// 用 fakeUpstream。
type fakeLive struct {
	*fakeUpstream
	mu         sync.Mutex
	live       []agentserver.Frame
	err        error
	failAfterN int // 成功发送 n 块之后断线（-1 = 不断）
}

func (f *fakeLive) SendLive(_ context.Context, fr agentserver.Frame) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAfterN >= 0 && len(f.live) >= f.failAfterN {
		f.err = errLiveBroken
	}
	if f.err != nil {
		return f.err
	}
	f.live = append(f.live, fr)
	return nil
}

func (f *fakeLive) liveSnapshot() []agentserver.Frame {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agentserver.Frame(nil), f.live...)
}

func (f *fakeLive) failAfter(n int) {
	f.mu.Lock()
	f.failAfterN = n
	f.mu.Unlock()
}

// errLiveBroken 是 SendLive 注入的错误（模拟断线）。
var errLiveBroken = assertError("live broken")

// assertError 构造错误（测试辅助）。
func assertError(msg string) error { return &liveErr{msg} }

type liveErr struct{ msg string }

func (e *liveErr) Error() string { return e.msg }

// newLiveManager 构造带直写记录的会话管理器。
func newLiveManager(t *testing.T, mutate func(*SessionConfig)) (*SessionManager, *fakeLive) {
	t.Helper()
	live := &fakeLive{fakeUpstream: &fakeUpstream{}, failAfterN: -1}
	m, _ := newTestManager(t, func(c *SessionConfig) {
		c.Upstream = live
		if mutate != nil {
			mutate(c)
		}
	})
	return m, live
}

// fetchFrame 组一条合法的 image.fetch。
func fetchFrame(rid, cwd, sid, line string, n int, variant string) agentserver.Frame {
	return agentserver.Frame{
		Type: agentserver.FrameImageFetch, RequestID: rid, SessionRowID: "row-img",
		Cwd: cwd, ClaudeSessionID: sid, LineID: line, ImageIndex: n, Variant: variant,
	}
}

// seedImageTranscript 种一份带一行图片的 transcript，返回路径。
func seedImageTranscript(t *testing.T, m *SessionManager, folder, sid, lineUUID string, data []byte) string {
	t.Helper()
	path := m.transcriptPath(folder, sid)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	line := transcriptImageLine(t, sid, lineUUID, "2026-12-17T01:00:00Z", data)
	require.NoError(t, os.WriteFile(path, []byte(line+"\n"), 0o644))
	old := time.Date(2026, 12, 13, 1, 1, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(path, old, old))
	return path
}

// TestImageFetch_ValidationMatrix 策略门矩阵：每条拒绝恰好一帧
// image.chunk{error}，无数据。
func TestImageFetch_ValidationMatrix(t *testing.T) {
	// 缺 request_id 的帧无法路由错误帧（没有可回的终点）——不回复，只有
	// 日志与审计，单独断言。
	t.Run("缺 request_id 不回复", func(t *testing.T) {
		m, live := newLiveManager(t, nil)
		m.HandleCommand(fetchFrame("", "d", "sid", "line", 0, "preview"))
		time.Sleep(60 * time.Millisecond)
		assert.Empty(t, live.liveSnapshot())
	})
	tests := []struct {
		name  string
		frame agentserver.Frame
		want  string
	}{
		{"缺 line_id", agentserver.Frame{Type: agentserver.FrameImageFetch, RequestID: "r1",
			Cwd: "d", ClaudeSessionID: "sid", Variant: "preview"}, "invalid_frame"},
		{"负 image_index", fetchFrame("r2", "d", "sid", "line", -1, "preview"), "invalid_frame"},
		{"变体词汇外", fetchFrame("r3", "d", "sid", "line", 0, "thumbnail"), "invalid_frame"},
		{"记录键穿越", fetchFrame("r4", "d", "../evil", "line", 0, "preview"), "invalid_frame"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, live := newLiveManager(t, nil)
			m.HandleCommand(tc.frame)
			require.Eventually(t, func() bool {
				return len(live.liveSnapshot()) == 1
			}, 2*time.Second, 5*time.Millisecond)
			got := live.liveSnapshot()[0]
			assert.Equal(t, agentserver.FrameImageChunk, got.Type)
			assert.Equal(t, tc.want, got.Error)
			assert.Empty(t, got.Data)
		})
	}
}

// TestImageFetch_FolderNotAllowed 白名单外目录拒绝（读取类指令同样过白名单
// ——服务器永远不能命令代理读白名单外的目录）。
func TestImageFetch_FolderNotAllowed(t *testing.T) {
	m, live := newLiveManager(t, nil)
	m.HandleCommand(fetchFrame("r-f", `D:/not-allowed`, "sid", "line", 0, "preview"))
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 1
	}, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, agentserver.AgentRejectFolderNotAllowed, live.liveSnapshot()[0].Error)
}

// TestImageFetch_ModeOff mode=off 拒绝（图片是数据外流，读类指令也挡）。
func TestImageFetch_ModeOff(t *testing.T) {
	m, live := newLiveManager(t, func(c *SessionConfig) {
		c.Security.Mode = SecurityModeOff
	})
	m.HandleCommand(fetchFrame("r-off", startOf(m), "sid", "line", 0, "preview"))
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 1
	}, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, agentserver.AgentRejectModeOff, live.liveSnapshot()[0].Error)
}

// TestImageFetch_Paused 急停哨兵激活时拒绝。
func TestImageFetch_Paused(t *testing.T) {
	m, live := newLiveManager(t, nil)
	pauseFile := filepath.Join(t.TempDir(), "paused")
	require.NoError(t, os.WriteFile(pauseFile, []byte("x"), 0o644))
	m.cfg.Security.PauseFile = pauseFile
	m.HandleCommand(fetchFrame("r-p", startOf(m), "sid", "line", 0, "preview"))
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 1
	}, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, agentserver.AgentRejectAgentPaused, live.liveSnapshot()[0].Error)
}

// TestImageFetch_RateLimited 滑动窗口超限（测试缝把上限收窄到 1）。
func TestImageFetch_RateLimited(t *testing.T) {
	m, live := newLiveManager(t, func(c *SessionConfig) { c.ImageHourlyLimit = 1 })
	folder := startOf(m)
	m.HandleCommand(fetchFrame("r-1", folder, "ghost", "line", 0, "preview")) // 1 次记账
	m.HandleCommand(fetchFrame("r-2", folder, "ghost", "line", 0, "preview")) // 超限
	require.Eventually(t, func() bool {
		for _, f := range live.liveSnapshot() {
			if f.RequestID == "r-2" && f.Error == agentserver.AgentRejectRateLimited {
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond, "第二个请求应被滑动窗口拒绝")
}

// TestImageFetch_Busy 并发名额满时回 busy（同时 2）。
func TestImageFetch_Busy(t *testing.T) {
	m, live := newLiveManager(t, nil)
	require.True(t, m.images.acquire())
	require.True(t, m.images.acquire())
	m.HandleCommand(fetchFrame("r-b", startOf(m), "ghost", "line", 0, "preview"))
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 1
	}, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, agentserver.ErrImageBusyAgent, live.liveSnapshot()[0].Error)
	m.images.release()
	m.images.release()
}

// —— 定位矩阵 ——

// TestImageFetch_LocateMatrix 文件/行/块缺失与 alt 兜底。
func TestImageFetch_LocateMatrix(t *testing.T) {
	png := pngBytes(t, 2, 2)
	tests := []struct {
		name    string
		sid     string
		lineID  string
		n       int
		variant string
		want    string
	}{
		{"文件不在", "ghost-sid", "img-1", 0, "original", "image_not_found"},
		{"行不在", "seed-sid", "other-line", 0, "original", "image_not_found"},
		{"块序号越界", "seed-sid", "img-1", 1, "original", "image_not_found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, live := newLiveManager(t, nil)
			folder := startOf(m)
			seedImageTranscript(t, m, folder, "seed-sid", "img-1", png)
			m.HandleCommand(fetchFrame("r-"+tc.sid, folder, tc.sid, tc.lineID, tc.n, tc.variant))
			require.Eventually(t, func() bool {
				return len(live.liveSnapshot()) == 1
			}, 2*time.Second, 5*time.Millisecond)
			assert.Equal(t, tc.want, live.liveSnapshot()[0].Error)
		})
	}

	t.Run("sid 文件不在但 alt 命中", func(t *testing.T) {
		m, live := newLiveManager(t, nil)
		folder := startOf(m)
		seedImageTranscript(t, m, folder, "alt-sid", "img-2", png)
		frame := fetchFrame("r-alt", folder, "missing-sid", "img-2", 0, "original")
		frame.AltClaudeSessionID = "alt-sid"
		m.HandleCommand(frame)
		require.Eventually(t, func() bool {
			frames := live.liveSnapshot()
			return len(frames) >= 1 && frames[0].Last
		}, 2*time.Second, 5*time.Millisecond)
		assert.Empty(t, live.liveSnapshot()[0].Error)
	})

	t.Run("base64 损坏回 image_not_found", func(t *testing.T) {
		m, live := newLiveManager(t, nil)
		folder := startOf(m)
		path := m.transcriptPath(folder, "corrupt-sid")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		bad := `{"parentUuid":null,"type":"user","message":{"role":"user","content":[` +
			`{"type":"tool_result","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"!!!!"}}]}]},` +
			`"uuid":"img-bad","timestamp":"2026-12-17T01:00:00Z","sessionId":"corrupt-sid"}`
		require.NoError(t, os.WriteFile(path, []byte(bad+"\n"), 0o644))
		m.HandleCommand(fetchFrame("r-bad", folder, "corrupt-sid", "img-bad", 0, "original"))
		require.Eventually(t, func() bool {
			return len(live.liveSnapshot()) == 1
		}, 2*time.Second, 5*time.Millisecond)
		assert.Equal(t, "image_not_found", live.liveSnapshot()[0].Error)
	})
}

// TestImageFetch_ChunkShapes 两块步长的原图（384KiB 步长 + 1000 字节余）：
// 2 块、index 连续、首块带 media_type/total_bytes、末块 last、块内独立补齐
// 的 base64 解码长度正确（票 54 审查：512KiB base64/块把断连门槛压到慢上
// 行也扛得住，服务端对块大小无假设）。
func TestImageFetch_ChunkShapes(t *testing.T) {
	m, live := newLiveManager(t, nil)
	folder := startOf(m)
	data := make([]byte, agentserver.ImageChunkRawBytes+1000)
	for i := range data {
		data[i] = byte(i * 7)
	}
	seedImageTranscript(t, m, folder, "chunk-sid", "img-chunk", data)
	m.HandleCommand(fetchFrame("r-c", folder, "chunk-sid", "img-chunk", 0, "original"))
	require.Eventually(t, func() bool {
		frames := live.liveSnapshot()
		return len(frames) == 2 && frames[1].Last
	}, 3*time.Second, 5*time.Millisecond, "应恰好两块且第二块 last")

	frames := live.liveSnapshot()
	require.Len(t, frames, 2)
	first, second := frames[0], frames[1]
	assert.Equal(t, 0, first.Index)
	assert.Equal(t, 1, second.Index)
	assert.Equal(t, "image/png", first.MediaType)
	assert.Equal(t, len(data), first.TotalBytes)
	assert.False(t, first.Last)
	assert.True(t, second.Last)
	assert.Empty(t, second.MediaType, "只有首块带媒体类型")

	dec1, err := base64.StdEncoding.DecodeString(first.Data)
	require.NoError(t, err)
	dec2, err := base64.StdEncoding.DecodeString(second.Data)
	require.NoError(t, err)
	assert.Equal(t, agentserver.ImageChunkRawBytes, len(dec1), "首块恰一个步长的原始字节")
	assert.Equal(t, 1000, len(dec2))
	// base64 块内独立补齐：384KiB（3 的倍数）编码后恰 512KiB。
	assert.Len(t, first.Data, (agentserver.ImageChunkRawBytes/3)*4)
	assert.Equal(t, agentserver.ImageChunkRawBytes/3*4, 512<<10, "步长与 512KiB base64 对齐")
	assert.Equal(t, append(dec1, dec2...), data, "两块拼接与原字节逐位一致")
}

// TestImageFetch_WindowGates 流控：window=1 时第二块必须等到 ack 才发。
func TestImageFetch_WindowGates(t *testing.T) {
	m, live := newLiveManager(t, nil)
	folder := startOf(m)
	data := make([]byte, agentserver.ImageChunkRawBytes*3) // 3 块
	seedImageTranscript(t, m, folder, "win-sid", "img-win", data)
	frame := fetchFrame("r-w", folder, "win-sid", "img-win", 0, "original")
	frame.Window = 1
	m.HandleCommand(frame)
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 1
	}, 3*time.Second, 5*time.Millisecond, "首块立即发出")
	time.Sleep(60 * time.Millisecond)
	assert.Len(t, live.liveSnapshot(), 1, "window=1 下没有 ack 不发第二块")
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameImageAck, RequestID: "r-w", Index: 0})
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 2
	}, 3*time.Second, 5*time.Millisecond, "ack(0) 放行第二块")
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameImageAck, RequestID: "r-w", Index: 1})
	require.Eventually(t, func() bool {
		frames := live.liveSnapshot()
		return len(frames) == 3 && frames[2].Last
	}, 3*time.Second, 5*time.Millisecond, "ack(1) 放行末块")
}

// TestImageFetch_SendLiveFailureStopsChunks 直写失败即中止：不再发后续块、
// 不进出站队列（断线即弃、不补发）。
func TestImageFetch_SendLiveFailureStopsChunks(t *testing.T) {
	m, live := newLiveManager(t, nil)
	folder := startOf(m)
	data := make([]byte, agentserver.ImageChunkRawBytes*3)
	seedImageTranscript(t, m, folder, "brk-sid", "img-brk", data)
	live.failAfter(1) // 首块之后断线
	m.HandleCommand(fetchFrame("r-b", folder, "brk-sid", "img-brk", 0, "original"))
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 1
	}, 3*time.Second, 5*time.Millisecond)
	time.Sleep(80 * time.Millisecond)
	assert.LessOrEqual(t, len(live.liveSnapshot()), 1, "失败后不再发后续块")
	assert.Empty(t, live.snapshot(), "分块帧不进出站队列")
}

// TestImageFetch_CancelStopsChunks cancel 立即生效：中止后不再发块。
func TestImageFetch_CancelStopsChunks(t *testing.T) {
	m, live := newLiveManager(t, nil)
	folder := startOf(m)
	data := make([]byte, agentserver.ImageChunkRawBytes*3)
	seedImageTranscript(t, m, folder, "cancel-sid", "img-cancel", data)
	frame := fetchFrame("r-x", folder, "cancel-sid", "img-cancel", 0, "original")
	frame.Window = 1
	m.HandleCommand(frame)
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 1
	}, 3*time.Second, 5*time.Millisecond)
	m.HandleCommand(agentserver.Frame{Type: agentserver.FrameImageCancel, RequestID: "r-x"})
	require.Eventually(t, func() bool {
		return m.images.lookup("r-x") == nil
	}, 3*time.Second, 5*time.Millisecond, "取消后请求应注销")
	time.Sleep(50 * time.Millisecond)
	assert.LessOrEqual(t, len(live.liveSnapshot()), 2, "取消后不再有新块（首块之后的窗口内至多一块）")
}

// TestImageFetch_PreviewVariantSmallPassthrough 预览变体的小图原字节透传。
func TestImageFetch_PreviewVariantSmallPassthrough(t *testing.T) {
	m, live := newLiveManager(t, nil)
	folder := startOf(m)
	png := pngBytes(t, 20, 20)
	seedImageTranscript(t, m, folder, "prev-sid", "img-prev", png)
	m.HandleCommand(fetchFrame("r-pv", folder, "prev-sid", "img-prev", 0, "preview"))
	require.Eventually(t, func() bool {
		frames := live.liveSnapshot()
		return len(frames) == 1 && frames[0].Last
	}, 3*time.Second, 5*time.Millisecond)
	got := live.liveSnapshot()[0]
	assert.Equal(t, "image/png", got.MediaType)
	assert.Equal(t, len(png), got.TotalBytes)
	dec, err := base64.StdEncoding.DecodeString(got.Data)
	require.NoError(t, err)
	assert.Equal(t, png, dec, "小图预览返回原字节")
}

// TestImageFetch_PreviewDownscales 长边超限的图：预览变体返回 JPEG。
func TestImageFetch_PreviewDownscales(t *testing.T) {
	m, live := newLiveManager(t, nil)
	folder := startOf(m)
	big := pngOf(t, gradientImage(3200, 200))
	seedImageTranscript(t, m, folder, "big-sid", "img-big", big)
	m.HandleCommand(fetchFrame("r-big", folder, "big-sid", "img-big", 0, "preview"))
	require.Eventually(t, func() bool {
		frames := live.liveSnapshot()
		return len(frames) == 1 && frames[0].Last
	}, 3*time.Second, 5*time.Millisecond)
	got := live.liveSnapshot()[0]
	assert.Equal(t, "image/jpeg", got.MediaType)
	dec, err := base64.StdEncoding.DecodeString(got.Data)
	require.NoError(t, err)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(dec))
	require.NoError(t, err)
	assert.Equal(t, 1600, cfg.Width, "预览长边缩到 1600")
	assert.Equal(t, 100, cfg.Height)
}

// TestImageFetch_OriginalOverLimit 超过 25MiB 的原图：original 变体回
// image_too_large（代理侧兜底）。
func TestImageFetch_OriginalOverLimit(t *testing.T) {
	m, live := newLiveManager(t, nil)
	folder := startOf(m)
	huge := make([]byte, agentserver.ImageOriginalMaxBytes+1024)
	for i := range huge {
		huge[i] = byte(i * 31)
	}
	seedImageTranscript(t, m, folder, "huge-sid", "img-huge", huge)
	m.HandleCommand(fetchFrame("r-h", folder, "huge-sid", "img-huge", 0, "original"))
	require.Eventually(t, func() bool {
		return len(live.liveSnapshot()) == 1
	}, 20*time.Second, 20*time.Millisecond, "超限原图的定位与解码在 -race 下需要数秒")
	assert.Equal(t, agentserver.ErrImageTooLargeAgent, live.liveSnapshot()[0].Error)
}

// TestImageFetch_SHA256Contract 帧上的可选 sha256（占位期望值）：相符通过、
// 不符回 image_not_found（宁可不发也不发错图）；缺省（旧服务端）跳过比对。
func TestImageFetch_SHA256Contract(t *testing.T) {
	png := pngBytes(t, 8, 8)
	sum := sha256.Sum256(png)
	want := hex.EncodeToString(sum[:])

	newSeeded := func(t *testing.T) (*SessionManager, *fakeLive, string) {
		m, live := newLiveManager(t, nil)
		seedImageTranscript(t, m, startOf(m), "sha-sid", "img-sha", png)
		return m, live, startOf(m)
	}

	t.Run("相符通过", func(t *testing.T) {
		m, live, folder := newSeeded(t)
		frame := fetchFrame("r-sha-ok", folder, "sha-sid", "img-sha", 0, "original")
		frame.SHA256 = want
		m.HandleCommand(frame)
		require.Eventually(t, func() bool {
			for _, f := range live.liveSnapshot() {
				if f.RequestID == "r-sha-ok" && f.Last {
					return true
				}
			}
			return false
		}, 3*time.Second, 5*time.Millisecond, "相符应走完分块")
		for _, f := range live.liveSnapshot() {
			assert.Empty(t, f.Error, "相符不应有错误帧")
		}
	})

	t.Run("不符回 image_not_found", func(t *testing.T) {
		m, live, folder := newSeeded(t)
		frame := fetchFrame("r-sha-bad", folder, "sha-sid", "img-sha", 0, "original")
		frame.SHA256 = strings.Repeat("ab", 32)
		m.HandleCommand(frame)
		require.Eventually(t, func() bool {
			return len(live.liveSnapshot()) == 1
		}, 3*time.Second, 5*time.Millisecond)
		got := live.liveSnapshot()[0]
		assert.Equal(t, agentserver.ErrImageNotFoundAgent, got.Error)
		assert.Empty(t, got.Data, "不符时不发任何数据块")
	})

	t.Run("缺省跳过比对（旧服务端兼容）", func(t *testing.T) {
		m, live, folder := newSeeded(t)
		m.HandleCommand(fetchFrame("r-sha-none", folder, "sha-sid", "img-sha", 0, "original"))
		require.Eventually(t, func() bool {
			for _, f := range live.liveSnapshot() {
				if f.RequestID == "r-sha-none" && f.Last {
					return true
				}
			}
			return false
		}, 3*time.Second, 5*time.Millisecond)
	})
}

// TestImageFetch_PreviewPassthroughOverLimit 透传预览同样受原图上限约束：
// 解不了的格式（WebP）超过 25MiB 时 preview 变体回 image_too_large，不再
// 整张当“预览”送出（票 54 审查发现）；小 WebP 仍按透传出原字节。
func TestImageFetch_PreviewPassthroughOverLimit(t *testing.T) {
	m, live := newLiveManager(t, nil)
	folder := startOf(m)

	t.Run("超限透传回 image_too_large", func(t *testing.T) {
		// 无法解码的字节（WebP 头）超过原图上限——preview 变体不缩放，
		// 透传即整张原字节，必须被上限拦下。
		huge := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, agentserver.ImageOriginalMaxBytes)...)
		seedImageTranscript(t, m, folder, "webp-big", "img-webp-big", huge)
		m.HandleCommand(fetchFrame("r-wb", folder, "webp-big", "img-webp-big", 0, "preview"))
		require.Eventually(t, func() bool {
			for _, f := range live.liveSnapshot() {
				if f.RequestID == "r-wb" && f.Error != "" {
					return true
				}
			}
			return false
		}, 20*time.Second, 20*time.Millisecond, "-race 下定位 25MiB 行需要数秒")
		found := false
		for _, f := range live.liveSnapshot() {
			if f.RequestID == "r-wb" {
				found = true
				assert.Equal(t, agentserver.ErrImageTooLargeAgent, f.Error)
				assert.Empty(t, f.Data)
			}
		}
		assert.True(t, found, "应有终止错误帧")
	})

	t.Run("小 WebP 透传照常", func(t *testing.T) {
		webp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), []byte{1, 2, 3, 4}...)
		seedImageTranscript(t, m, folder, "webp-small", "img-webp-small", webp)
		m.HandleCommand(fetchFrame("r-ws", folder, "webp-small", "img-webp-small", 0, "preview"))
		require.Eventually(t, func() bool {
			for _, f := range live.liveSnapshot() {
				if f.RequestID == "r-ws" && f.Last {
					return true
				}
			}
			return false
		}, 3*time.Second, 5*time.Millisecond)
		for _, f := range live.liveSnapshot() {
			if f.RequestID == "r-ws" && f.Last {
				dec, err := base64.StdEncoding.DecodeString(f.Data)
				require.NoError(t, err)
				assert.Equal(t, webp, dec, "解不了的格式按原字节透传")
			}
		}
	})
}

// TestImageFetch_AuditTrail 取图审计：拒绝与成功各一条（只记 id/变体/字节）。
func TestImageFetch_AuditTrail(t *testing.T) {
	auditPath := filepath.Join(t.TempDir(), "audit.jsonl")
	audit, err := openAuditOrSkip(auditPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = audit.Close() })

	m, live := newLiveManager(t, func(c *SessionConfig) { c.Audit = audit })
	folder := startOf(m)
	png := pngBytes(t, 4, 4)
	seedImageTranscript(t, m, folder, "aud-sid", "img-aud", png)

	m.HandleCommand(fetchFrame("r-a1", `D:/nowhere`, "aud-sid", "img-aud", 0, "preview")) // 拒绝
	m.HandleCommand(fetchFrame("r-a2", folder, "aud-sid", "img-aud", 0, "preview"))       // 成功
	require.Eventually(t, func() bool {
		for _, f := range live.liveSnapshot() {
			if f.RequestID == "r-a2" && f.Last {
				return true
			}
		}
		return false
	}, 3*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool {
		return len(readAuditEntries(t, auditPath)) >= 2
	}, 3*time.Second, 10*time.Millisecond)
	entries := readAuditEntries(t, auditPath)
	var found []AuditEntry
	for _, e := range entries {
		if e.Action == "image.fetch" {
			found = append(found, e)
		}
	}
	require.Len(t, found, 2, "拒绝与成功各一条")
	assert.Equal(t, agentserver.AgentRejectFolderNotAllowed, found[0].Reason)
	assert.NotEmpty(t, found[1].Tool, "成功条目带变体")
	assert.Positive(t, found[1].Count, "成功条目带字节数")
}

// openAuditOrSkip 打开审计文件（无真实 HOME 依赖）。
func openAuditOrSkip(path string) (*AuditLog, error) {
	return OpenAuditLog(path)
}
