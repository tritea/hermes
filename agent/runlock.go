// 运行锁（票 69，spec 决策 81）：远程助手主进程在配置加载成功后以独占方式
// 打开 `~/.hermes-agent/locks/<配置路径哈希>.lock` 并持有到进程退出（defer
// 释放）；转发 hook 在转发前用同样的打开方式探测——打不开（共享冲突/锁忙）
// = 远程助手在运行 → 照常上报；打开成功 = 没在运行 → 不上报、直接放行；
// 其他错误 = 判断不出 → 照常转发（现状）。句柄随进程消亡由系统释放（崩溃、
// taskkill /F、断电都一样，research §13.11 F 实测），不依赖远程助手自己清理。
//
// 锁按配置路径分：同一配置的两个实例只有一个拿得到锁（顺带补上防重复启动）；
// 不同配置互不影响，与"hook 条目按配置分"一起支撑多实例并行。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// errLockBusy 标记锁被别的进程持有（探测/获取两侧）：调用方据此区分"已有
// 同配置实例在运行"与真正的打开失败。错误原文不含配置路径（锁文件名是哈
// 希），可以安全打印。
var errLockBusy = errors.New("运行锁被其他进程持有")

// 并发自撞的复询参数（票 69 审查修复 1）：两个转发 hook 并发探测时，一方
// "独占打开又立刻关上"的只存在于微秒窗口，另一方可能恰好看到"被占用"→
// 误判"在运行"而照常转发（击穿"远程助手不在运行时对话不出电脑"的保证）；
// 镜像方向是远程助手启动时撞上探测的瞬时独占而误判"重复实例"退出。两侧
// 都先复询：被占用时隔 runLockRetryDelay 再试 runLockRetries 次，仍被占用
// 才下结论。真实的持有者整个进程生命周期都持有，远长于复询窗口。
const (
	runLockRetryDelay = 60 * time.Millisecond
	runLockRetries    = 2
)

// LockState 是转发 hook 探测运行锁的结论（封闭词汇）。
type LockState string

const (
	// LockHeld：锁打不开——远程助手在运行。
	LockHeld LockState = "held"
	// LockFree：打开成功——远程助手没在运行（调用方应随即放行，不上报）。
	LockFree LockState = "free"
	// LockUnknown：判断不出（权限、路径、目录不可用）——照常转发（现状）。
	LockUnknown LockState = "unknown"
)

// normalizeConfigPath 把配置路径归一成锁名与意愿记录共用的键（票 69 §2.4）：
// 绝对路径 → 反斜杠换正斜杠 → path.Clean → Windows 小写（Windows 路径大小
// 写不敏感，与 samePath 同一把尺子；Unix 保留大小写）。空串原样返回——
// 没有 --config 的实例共用一把锁（同一份缺省配置）。
func normalizeConfigPath(cfgPath string) string {
	p := strings.ReplaceAll(strings.TrimSpace(cfgPath), `\`, `/`)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = strings.ReplaceAll(abs, `\`, `/`)
	}
	p = path.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// runLockName 是锁文件名：归一化配置路径 sha256 的前 16 个十六进制字符。
// 哈希让含空格/中文的路径不需要转义就能进文件名，也不把配置路径留在目录里。
func runLockName(cfgPath string) string {
	sum := sha256.Sum256([]byte(normalizeConfigPath(cfgPath)))
	return hex.EncodeToString(sum[:])[:16]
}

// RunLockPath 是某个配置的运行锁文件路径（dir 为空用缺省锁目录）。
func RunLockPath(cfgPath, dir string) string {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultRunLockDir()
	}
	return filepath.Join(dir, runLockName(cfgPath)+".lock")
}

// RunLock 是主进程持有的运行锁句柄；Release 幂等（defer 双保险不出错）。
type RunLock struct {
	once    sync.Once
	closer  io.Closer
	cfgPath string
}

// AcquireRunLock 以独占方式打开 cfgPath 的运行锁：拿到 → 调用方持有到进程
// 退出（defer Release）；锁已被持有 → errLockBusy（同一配置已有实例在运行）；
// 其他错误（建目录失败等）→ 原样返回，调用方自行决定放不放行（主进程选择
// 退出，转发 hook 的探测不走这里）。"被占用"先复询（审查修复 1 镜像方向：
// 启动撞上并发探测的瞬时独占，不能误判重复实例）。
func AcquireRunLock(cfgPath, dir string) (*RunLock, error) {
	if strings.TrimSpace(dir) == "" {
		dir = DefaultRunLockDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.New("failed to create run lock dir")
	}
	closer, err := acquireRunLockWithRetry(RunLockPath(cfgPath, dir), acquireLockFile, runLockRetryDelay, runLockRetries)
	if err != nil {
		return nil, err
	}
	return &RunLock{closer: closer, cfgPath: cfgPath}, nil
}

// Release 释放锁（幂等）。进程退出时由 defer 调用；句柄随进程消亡也会被
// 系统关闭，Release 只是让"同进程先拿后探"的语义立刻成立。
func (l *RunLock) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() { _ = l.closer.Close() })
}

// ProbeRunLock 探测 cfgPath 的运行锁（转发 hook 与 --hooks status 用）：
// 只判断，不建目录——锁目录还不存在（这台机器从未跑过新版远程助手）时按
// LockUnknown 处理，转发照旧（与今天的转发行为一致，不会悄悄关掉上报）。
// 配置路径为空同样 LockUnknown（调用方照常转发）。"被占用"的结论经复询
// 确认（见 runLockRetryDelay 的注释）。
func ProbeRunLock(cfgPath, dir string) LockState {
	if strings.TrimSpace(cfgPath) == "" {
		return LockUnknown
	}
	if strings.TrimSpace(dir) == "" {
		dir = DefaultRunLockDir()
	}
	return probeRunLockWithRetry(RunLockPath(cfgPath, dir), probeLockFile, runLockRetryDelay, runLockRetries)
}

// probeRunLockWithRetry 是探测的复询包装："被占用"时隔 delay 复探 retries
// 次（任一次非"被占用"即收）；空闲与判断不出不重试——真持有者一直持有，
// 看到空闲就是空闲。probe 参数是测试缝。
func probeRunLockWithRetry(path string, probe func(string) LockState, delay time.Duration, retries int) LockState {
	state := probe(path)
	for i := 0; state == LockHeld && i < retries; i++ {
		time.Sleep(delay)
		state = probe(path)
	}
	return state
}

// acquireRunLockWithRetry 是获取的复询包装："被占用"时隔 delay 再试
// retries 次（任一次成功即收）；其他错误不复试原样返回。acquire 参数是
// 测试缝。
func acquireRunLockWithRetry(path string, acquire func(string) (io.Closer, error), delay time.Duration, retries int) (io.Closer, error) {
	closer, err := acquire(path)
	for i := 0; errors.Is(err, errLockBusy) && i < retries; i++ {
		time.Sleep(delay)
		closer, err = acquire(path)
	}
	return closer, err
}
