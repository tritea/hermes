// 运行锁的用例（票 69）：归一化与锁名、同进程"先拿后探/释放"、目录不可用
// 判"判断不出"、持有者被 Kill 后系统释放锁（测试二进制自身当持有者子进程）。
// 全部用 t.TempDir()，不碰真实 ~/.hermes-agent/。
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRunLockName_NormalizesPath 归一化（§2.4）：反斜杠换正斜杠、绝对化、
// Windows 上大小写归一——两个写法不同的同一配置路径算出同一个锁名；不同
// 路径算出不同锁名。Unix 保留大小写（路径大小写敏感），只钉斜杠方向。
func TestRunLockName_NormalizesPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		assert.Equal(t, runLockName(`C:\Cfg\Agent.YAML`), runLockName(`c:/cfg/agent.yaml`),
			"反斜杠与大小写差异不改变锁名")
		assert.Equal(t, runLockName(`C:\Cfg\Agent.YAML`), runLockName(`C:/Cfg/./Agent.YAML`),
			"冗余段不改变锁名")
		assert.NotEqual(t, runLockName(`C:\a\agent.yaml`), runLockName(`C:\b\agent.yaml`))
	} else {
		assert.Equal(t, runLockName(`/opt/cfg/agent.yaml`), runLockName(`/opt/cfg/./agent.yaml`),
			"冗余段不改变锁名")
		assert.NotEqual(t, runLockName(`/opt/CFG/agent.yaml`), runLockName(`/opt/cfg/agent.yaml`),
			"Unix 路径大小写敏感，不归一")
	}
	// 相对路径先按进程当前目录绝对化（不 Chdir——进程级状态会影响别的用例）。
	abs, err := filepath.Abs("agent.yaml")
	require.NoError(t, err)
	assert.Equal(t, runLockName(abs), runLockName("agent.yaml"))
}

// TestRunLock_AcquireProbeRelease 同进程先拿后探：持有期间探测必为
// LockHeld；Release 之后必为 LockFree（Windows 共享模式按句柄算，同进程
// 第二次打开同样冲突；Unix flock 按打开文件描述算，同进程两次 open 同样
// 冲突）。Release 幂等，二次调用不再出错。
func TestRunLock_AcquireProbeRelease(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "agent.yaml")

	lock, err := AcquireRunLock(cfgPath, dir)
	require.NoError(t, err)
	assert.Equal(t, LockHeld, ProbeRunLock(cfgPath, dir), "持有期间探测=在运行")
	assert.FileExists(t, RunLockPath(cfgPath, dir))

	lock.Release()
	lock.Release() // 幂等
	assert.Equal(t, LockFree, ProbeRunLock(cfgPath, dir), "释放后探测=没在运行")

	// 释放后能再次拿到（模拟远程助手重启）。
	again, err := AcquireRunLock(cfgPath, dir)
	require.NoError(t, err)
	assert.Equal(t, LockHeld, ProbeRunLock(cfgPath, dir))
	again.Release()

	// 第二个实例拿不到同一配置的锁（防重复启动）。
	first, err := AcquireRunLock(cfgPath, dir)
	require.NoError(t, err)
	defer first.Release()
	_, err = AcquireRunLock(cfgPath, dir)
	require.ErrorIs(t, err, errLockBusy, "同配置第二个实例拿不到锁")
}

// TestRunLock_UnknownOnBadDir 锁目录位置是个文件（或配置路径为空）时探测
// 判"判断不出"——转发 hook 据此照常转发（现状），不会悄悄关掉上报。
func TestRunLock_UnknownOnBadDir(t *testing.T) {
	fileAsDir := filepath.Join(t.TempDir(), "occupied")
	require.NoError(t, os.WriteFile(fileAsDir, []byte("x"), 0o600))

	assert.Equal(t, LockUnknown, ProbeRunLock(filepath.Join(t.TempDir(), "agent.yaml"), fileAsDir))
	assert.Equal(t, LockUnknown, ProbeRunLock("", filepath.Join(t.TempDir(), "locks")))
}

// TestRunLock_ReleasedWhenHolderKilled 持有者被强杀后锁立即失效（research
// §13.11 F 的实测语义）：测试二进制自身以子进程身份持锁（环境变量
// HERMES_TEST_RUNLOCK_HOLDER=1 触发），父进程 Kill 后轮询探测，2 秒内必须
// 变成"没在运行"——不依赖持有者自己清理。
func TestRunLock_ReleasedWhenHolderKilled(t *testing.T) {
	if os.Getenv("HERMES_TEST_RUNLOCK_HOLDER") == "1" {
		holdRunLockForTest() // 阻塞到被父进程 Kill；返回即子进程退出
		return
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "agent.yaml")
	cmd := exec.Command(os.Args[0], "-test.run=TestRunLock_ReleasedWhenHolderKilled$", "-test.timeout=60s")
	cmd.Env = append(os.Environ(),
		"HERMES_TEST_RUNLOCK_HOLDER=1",
		"HERMES_TEST_RUNLOCK_CFG="+cfgPath,
		"HERMES_TEST_RUNLOCK_DIR="+dir,
	)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderr syncBuffer // hookrelay_test.go 的互斥缓冲（子进程协程并发写）
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	// 等子进程报"已持有"（拿不到锁的子进程以非 0 退出，stderr 有原文）。
	line := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if scanner.Text() == "held" {
				line <- "held"
				return
			}
		}
		close(line)
	}()
	select {
	case <-line:
	case <-time.After(30 * time.Second):
		t.Fatalf("子进程 30 秒内没报告持锁：%s", stderr.String())
	}
	require.Equal(t, LockHeld, ProbeRunLock(cfgPath, dir), "子进程持有期间探测=在运行")

	require.NoError(t, cmd.Process.Kill())
	_, _ = cmd.Process.Wait()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if ProbeRunLock(cfgPath, dir) == LockFree {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("持有者被 Kill 后 2 秒内锁应释放（最后 stderr：%s）", stderr.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// holdRunLockForTest 是子进程入口：持锁、报一行 "held"、阻塞到被杀。
func holdRunLockForTest() {
	lock, err := AcquireRunLock(os.Getenv("HERMES_TEST_RUNLOCK_CFG"), os.Getenv("HERMES_TEST_RUNLOCK_DIR"))
	if err != nil {
		os.Exit(3)
	}
	defer lock.Release()
	fmt.Println("held")
	time.Sleep(60 * time.Second)
	os.Exit(0)
}

// TestProbeRunLock_RetriesTransientHold 复探（票 69 审查修复 1）：并发自撞
// 的"独占打开又立刻关上"只有微秒级窗口——第一次"被占用"时隔delay 复探，
// 第二次"没在运行"即下最终结论（安全方向：不上报）。
func TestProbeRunLock_RetriesTransientHold(t *testing.T) {
	calls := 0
	fake := func(string) LockState {
		calls++
		if calls == 1 {
			return LockHeld
		}
		return LockFree
	}
	got := probeRunLockWithRetry("p", fake, time.Millisecond, runLockRetries)
	assert.Equal(t, LockFree, got, "瞬时被占用复探后判'没在运行'")
	assert.Equal(t, 2, calls, "复探一次即收")
}

// TestProbeRunLock_KeepsHeldWhenGenuinelyHeld 真实的持有者整个进程生命周期
// 都持有——复探耗尽仍"被占用"才下"在运行"的结论（照常转发）。
func TestProbeRunLock_KeepsHeldWhenGenuinelyHeld(t *testing.T) {
	calls := 0
	fake := func(string) LockState {
		calls++
		return LockHeld
	}
	got := probeRunLockWithRetry("p", fake, time.Millisecond, runLockRetries)
	assert.Equal(t, LockHeld, got)
	assert.Equal(t, 1+runLockRetries, calls, "首次 + 复探 N 次")
}

// TestProbeRunLock_PassesThroughUnknownOrFree 非"被占用"的结论不重试：
// 空闲/判断不出原样返回（空闲不重试——真持有者一直持有，看到空闲就是空闲）。
func TestProbeRunLock_PassesThroughUnknownOrFree(t *testing.T) {
	for _, want := range []LockState{LockFree, LockUnknown} {
		calls := 0
		fake := func(string) LockState { calls++; return want }
		got := probeRunLockWithRetry("p", fake, time.Millisecond, runLockRetries)
		assert.Equal(t, want, got)
		assert.Equal(t, 1, calls, "不重试")
	}
}

// fakeAcquire 按序返回的获取桩（busy 计数与结果可编程）。
type fakeAcquire struct {
	results []error // 逐次调用的结果；nil = 成功（返回 closer）
	calls   int
}

func (f *fakeAcquire) acquire(string) (io.Closer, error) {
	res := f.results[min(f.calls, len(f.results)-1)]
	f.calls++
	if res == nil {
		return fakeCloser{}, nil
	}
	return nil, res
}

type fakeCloser struct{}

func (fakeCloser) Close() error { return nil }

// TestAcquireRunLock_RetriesTransientBusy 获取同样复试（票 69 审查修复 1
// 镜像方向）：远程助手启动时撞上并发探测的瞬时独占，不能误判"重复实例"
// 而退出。
func TestAcquireRunLock_RetriesTransientBusy(t *testing.T) {
	fake := &fakeAcquire{results: []error{errLockBusy, nil}}
	closer, err := acquireRunLockWithRetry("p", fake.acquire, time.Millisecond, runLockRetries)
	require.NoError(t, err, "瞬时被占用复试后应拿到锁")
	require.NotNil(t, closer)
	assert.Equal(t, 2, fake.calls)
}

// TestAcquireRunLock_BusyAfterRetries 真重复实例（一直被占用）耗尽复试才
// 下结论，错误仍是 errLockBusy。
func TestAcquireRunLock_BusyAfterRetries(t *testing.T) {
	fake := &fakeAcquire{results: []error{errLockBusy}}
	_, err := acquireRunLockWithRetry("p", fake.acquire, time.Millisecond, runLockRetries)
	require.ErrorIs(t, err, errLockBusy)
	assert.Equal(t, 1+runLockRetries, fake.calls)
}

// TestAcquireRunLock_NonBusyFailsFast 拿锁的其他错误（目录建不了等）不复试，
// 原样返回。
func TestAcquireRunLock_NonBusyFailsFast(t *testing.T) {
	other := errors.New("disk gone")
	fake := &fakeAcquire{results: []error{other}}
	_, err := acquireRunLockWithRetry("p", fake.acquire, time.Millisecond, runLockRetries)
	require.ErrorIs(t, err, other)
	assert.Equal(t, 1, fake.calls, "非 busy 不复试")
}

// TestProbeRunLock_ConcurrentOnFreeLock 并发自撞的实文件冒烟：锁没人持有
// 时并发探测，最终结论必须全是"没在运行"——修复前两个探测并发时可能有一
// 方在微秒窗口内看到"被占用"（照常转发，击穿"不在运行不出电脑"）。
func TestProbeRunLock_ConcurrentOnFreeLock(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "agent.yaml")
	const workers, rounds = 8, 20
	var wg sync.WaitGroup
	errCh := make(chan LockState, workers*rounds)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				errCh <- ProbeRunLock(cfgPath, dir)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for state := range errCh {
		assert.Equal(t, LockFree, state, "锁空闲时并发探测不得得出'在运行'")
	}
}
