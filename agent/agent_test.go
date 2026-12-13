// agent 包的测试宿主（票 02，BDD）：TestMain 把假 claude（testsupport/
// claudefake）编译成可执行文件供用例注入 --claude-path；测试绝不调用真
// claude（成本与不确定性）。用例一律包内白盒（package main）。
package main

import (
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// fakeClaudePath 是编译好的假 claude 可执行文件（TestMain 填充）。
var fakeClaudePath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "hermes-agent-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		os.Exit(1)
	}
	bin := filepath.Join(dir, "fakeclaude")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "./testsupport/claudefake")
	if out, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building claudefake failed: %v\n%s\n", err, out)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}
	fakeClaudePath = bin
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// fakeUpstream 记录会话管理器发出的帧（session manager 的下发通道假实现）。
type fakeUpstream struct {
	mu     sync.Mutex
	frames []agentserver.Frame
}

func (f *fakeUpstream) Send(frame agentserver.Frame) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frames = append(f.frames, frame)
	return nil
}

func (f *fakeUpstream) snapshot() []agentserver.Frame {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]agentserver.Frame, len(f.frames))
	copy(out, f.frames)
	return out
}

// awaitFrames 等到上游至少收到 want 帧，返回快照。
func (f *fakeUpstream) awaitFrames(t *testing.T, want int) []agentserver.Frame {
	t.Helper()
	require.Eventually(t, func() bool {
		return len(f.snapshot()) >= want
	}, 5*time.Second, 10*time.Millisecond, "应在超时前收到至少 %d 帧，实际 %d", want, len(f.snapshot()))
	return f.snapshot()
}

// newTestManager 构造会话管理器与其假上游：白名单是一个临时目录，假 claude
// 注入为进程路径。mutate 允许用例改配置（在 New 之前生效）。
func newTestManager(t *testing.T, mutate func(*SessionConfig)) (*SessionManager, *fakeUpstream) {
	t.Helper()
	up := &fakeUpstream{}
	cfg := SessionConfig{
		Folders:     []string{t.TempDir()},
		MaxSessions: 2,
		ClaudePath:  fakeClaudePath,
		Upstream:    up,
		Clock:       systemClock{},
		Log:         testLogger(t),
		// 票 23：测试环境的 env 白名单放行假 claude 的行为开关（
		// FAKE_CLAUDE_* 全部透传）；生产默认基线由 SecurityConfig.Resolved
		// 统一兜底，此处不经过。
		// 票 24：既有行为用例显式关闭签名门禁（生产默认是 all——未配对设
		// 备的指令一律拒绝；这些用例钉的是会话/上传行为，不是签名）。
		Security: SecurityConfig{EnvAllow: []string{"*"}, RequireSigned: SecuritySignOff},
		// 票 05b：transcript 扫描根固定到临时目录，绝不读写真实 HOME。
		ProjectsRoot: t.TempDir(),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	m := NewSessionManager(cfg)
	// 测试结束停掉全部子进程：Windows 上活着的进程占着 cwd，TempDir
	// 清不掉，测试会被 cleanup 标失败。
	t.Cleanup(func() { m.Shutdown(2 * time.Second) })
	return m, up
}

// frameTypes 取快照里的帧类型序列（断言状态推进顺序用）。
func frameTypes(frames []agentserver.Frame) []string {
	out := make([]string, len(frames))
	for i := range frames {
		out[i] = frames[i].Type
	}
	return out
}

// testLogger 是打到测试输出的日志（失败时可见）。
func testLogger(t *testing.T) *slog.Logger {
	t.Helper()
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
}
