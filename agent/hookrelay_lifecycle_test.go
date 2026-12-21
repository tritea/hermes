// 转发 hook 的启停与收件箱记录用例（票 69）：探测"没在运行"→ 一个请求都
// 不发、审计零条、退 0；探测"判断不出"照常转发；收件箱条目只在环境变量齐
// 全、会话键合法、cwd 在允许的文件夹时写（0600）；SessionEnd 删除；stderr
// 与审计里搜不到地址与令牌。
package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// heldStub 是转发 hook 既有用例共用的探测桩：报告"远程助手在运行"——探测
// 之后的行为与票 69 之前完全一致。
func heldStub(string) LockState { return LockHeld }

// freeStub 报告"没在运行"。
func freeStub(string) LockState { return LockFree }

// relayTestSocket 与 relayTestToken 是收件箱用例的占位值（无真实凭据）。
const (
	relayTestSocket = `\\.\pipe\LOCAL\cc-msg-test-placeholder`
	relayTestToken  = "cc-msg-test-placeholder-token"
)

// relayCaptureServer 起一个把每次请求计数的 httptest 服务器（回应 `{}`）。
func relayCaptureServer(t *testing.T, counter func()) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counter()
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestHookRelay_NotRunningRelaysNothing 探测"没在运行"→ 不上报：一个请求
// 都不发、审计零条、stdout 空、退 0（Claude Code 不被拦住）。收件箱条目照
// 常记录（记录不依赖运行锁）。
func TestHookRelay_NotRunningRelaysNothing(t *testing.T) {
	inside := t.TempDir()
	inboxDir := t.TempDir()
	var hits int
	srv := relayCaptureServer(t, func() { hits++ })
	cfgPath, auditPath := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")

	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:      relayArgs(cfgPath, "stop"),
		Stdin:     strings.NewReader(hookInputJSON(t, map[string]any{"cwd": inside, "session_id": "sid-69a"})),
		Stdout:    &stdout,
		Stderr:    &stderr,
		Getenv:    envLookup(map[string]string{inboxSocketEnv: relayTestSocket, inboxTokenEnv: relayTestToken}),
		InboxDir:  inboxDir,
		ProbeLock: freeStub,
	})
	assert.Equal(t, 0, code)
	assert.Empty(t, stdout.String(), "不上报则 stdout 空")
	assert.Zero(t, hits, "远程助手没在运行：一个请求都不发")
	assert.Empty(t, readAuditLog(t, auditPath), "不上报不落审计")
	assert.Contains(t, stderr.String(), "未在运行", "stderr 一行说明")

	entry, ok := readInboxEntry(inboxDir, "sid-69a")
	require.True(t, ok, "收件箱条目照常记录（不依赖运行锁）")
	assert.Equal(t, relayTestSocket, entry.Socket)
	assert.Equal(t, inside, entry.Cwd)
}

// TestHookRelay_ProbeUnknownRelays 探测"判断不出"（目录不可用等）→ 照常
// 转发（现状），不悄悄关掉上报。
func TestHookRelay_ProbeUnknownRelays(t *testing.T) {
	inside := t.TempDir()
	var hits int
	srv := relayCaptureServer(t, func() { hits++ })
	cfgPath, _ := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")

	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:      relayArgs(cfgPath, "stop"),
		Stdin:     strings.NewReader(hookInputJSON(t, map[string]any{"cwd": inside, "session_id": "sid-69b"})),
		Stdout:    &stdout,
		Stderr:    &stderr,
		Getenv:    envLookup(nil),
		InboxDir:  t.TempDir(),
		ProbeLock: func(string) LockState { return LockUnknown },
	})
	assert.Equal(t, 0, code)
	assert.Equal(t, 1, hits, "判断不出照常转发")
	assert.Equal(t, `{}`, stdout.String())
}

// TestHookRelay_AgentProcessSkipsInboxRecording 判断 1（远程助手自家进程）
// 在收件箱记录之前：自家进程的 hook 不留索引，照旧整段跳过。
func TestHookRelay_AgentProcessSkipsInboxRecording(t *testing.T) {
	inside := t.TempDir()
	inboxDir := t.TempDir()
	cfgPath, auditPath := writeRelayTestConfig(t, "http://127.0.0.1:1", []string{inside}, "hermes_x")

	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:     relayArgs(cfgPath, "stop"),
		Stdin:    strings.NewReader(hookInputJSON(t, map[string]any{"cwd": inside, "session_id": "sid-69c"})),
		Stdout:   &stdout,
		Stderr:   &stderr,
		Getenv:   envLookup(map[string]string{hookSessionEnv: "1", inboxSocketEnv: relayTestSocket, inboxTokenEnv: relayTestToken}),
		InboxDir: inboxDir,
	})
	assert.Equal(t, 0, code)
	_, ok := readInboxEntry(inboxDir, "sid-69c")
	assert.False(t, ok, "自家进程不留收件箱索引")
	assert.Empty(t, readAuditLog(t, auditPath))
}

// TestHookRelay_OutsideFolderRecordsNothing cwd 在白名单之外 → 一个字节的
// 收件箱索引都不写（范围外的会话不进任何本机记录）。
func TestHookRelay_OutsideFolderRecordsNothing(t *testing.T) {
	inside := t.TempDir()
	outside := t.TempDir()
	inboxDir := t.TempDir()
	cfgPath, _ := writeRelayTestConfig(t, "http://express.invalid", []string{inside}, "hermes_x")

	code, _, _ := runRelayForInbox(t, cfgPath, "stop", outside, "sid-69d", inboxDir, envLookup(map[string]string{inboxSocketEnv: relayTestSocket, inboxTokenEnv: relayTestToken}))
	assert.Equal(t, 0, code)
	entries, err := os.ReadDir(inboxDir)
	require.NoError(t, err)
	assert.Empty(t, entries, "范围外不写收件箱索引")
}

// TestHookRelay_RecordsInboxEntryWhenEnvPresent 环境变量齐全 → 覆盖写条目
// （0600、cwd 与 seen_at 齐全）；会话键非法（防路径穿越）不写；缺一个变量
// 不写（版本门禁：低于 2.1.234 的 Claude Code 不导出这两个变量）。
func TestHookRelay_RecordsInboxEntryWhenEnvPresent(t *testing.T) {
	inside := t.TempDir()
	inboxDir := t.TempDir()
	cfgPath, _ := writeRelayTestConfig(t, "http://express.invalid", []string{inside}, "hermes_x")

	run := func(sessionID string, env func(string) string) {
		t.Helper()
		code, _, _ := runRelayForInbox(t, cfgPath, "stop", inside, sessionID, inboxDir, env)
		require.Equal(t, 0, code)
	}

	run("sid-69e", envLookup(map[string]string{inboxSocketEnv: relayTestSocket, inboxTokenEnv: relayTestToken}))
	entry, ok := readInboxEntry(inboxDir, "sid-69e")
	require.True(t, ok, "环境变量齐全写条目")
	assert.Equal(t, relayTestSocket, entry.Socket)
	assert.Equal(t, relayTestToken, entry.Token)
	assert.Equal(t, inside, entry.Cwd)
	assert.NotEmpty(t, entry.SeenAt)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(inboxDir, "sid-69e.json"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "条目 0600")
	}

	// 覆盖写：同一会话键再上报一次就用新值（令牌轮换同理，最新一次生效）。
	run("sid-69e", envLookup(map[string]string{inboxSocketEnv: `\\.\pipe\LOCAL\cc-msg-test-rotated`, inboxTokenEnv: "cc-msg-test-rotated-token"}))
	entry, ok = readInboxEntry(inboxDir, "sid-69e")
	require.True(t, ok)
	assert.Equal(t, `\\.\pipe\LOCAL\cc-msg-test-rotated`, entry.Socket, "重复上报就是覆盖")

	// 坏会话键不写（防路径穿越）。
	run("../escape", envLookup(map[string]string{inboxSocketEnv: relayTestSocket, inboxTokenEnv: relayTestToken}))
	_, ok = readInboxEntry(inboxDir, "../escape")
	assert.False(t, ok, "非法会话键不写")
	_, err := os.Stat(filepath.Join(inboxDir, "escape.json"))
	assert.True(t, os.IsNotExist(err), "路径穿越不成立")

	// 缺令牌不写（版本门）。
	run("sid-69f", envLookup(map[string]string{inboxSocketEnv: relayTestSocket}))
	_, ok = readInboxEntry(inboxDir, "sid-69f")
	assert.False(t, ok, "变量缺一个不写")
}

// TestHookRelay_SessionEndRemovesEntry session-end 删除对应条目并顺手清理
// 30 天前的旧文件；新条目保留。
func TestHookRelay_SessionEndRemovesEntry(t *testing.T) {
	inside := t.TempDir()
	inboxDir := t.TempDir()
	cfgPath, _ := writeRelayTestConfig(t, "http://express.invalid", []string{inside}, "hermes_x")

	require.NoError(t, writeInboxEntry(inboxDir, "sid-69g", inboxEntry{
		Socket: relayTestSocket, Token: relayTestToken, Cwd: inside,
		SeenAt: time.Now().UTC().Format(time.RFC3339),
	}))
	require.NoError(t, writeInboxEntry(inboxDir, "sid-69h", inboxEntry{
		Socket: relayTestSocket, Token: relayTestToken, Cwd: inside,
		SeenAt: time.Now().UTC().Format(time.RFC3339),
	}))

	code, _, _ := runRelayForInbox(t, cfgPath, "session-end", inside, "sid-69g", inboxDir, envLookup(nil))
	require.Equal(t, 0, code)
	_, ok := readInboxEntry(inboxDir, "sid-69g")
	assert.False(t, ok, "session-end 删除对应条目")
	_, ok = readInboxEntry(inboxDir, "sid-69h")
	assert.True(t, ok, "别的条目保留")

	// 清理以文件修改时间为准：再造一个 31 天前修改的旧条目，重跑一次
	// session-end 触发顺手清理。
	stale := filepath.Join(inboxDir, "sid-69stale.json")
	require.NoError(t, os.WriteFile(stale, []byte("{}"), 0o600))
	past := time.Now().Add(-31 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(stale, past, past))
	code, _, _ = runRelayForInbox(t, cfgPath, "session-end", inside, "sid-69keep", inboxDir, envLookup(nil))
	require.Equal(t, 0, code)
	_, err := os.Stat(stale)
	assert.True(t, os.IsNotExist(err), "30 天前的旧条目被清理")
	_, ok = readInboxEntry(inboxDir, "sid-69h")
	assert.True(t, ok, "别的活条目仍在")
}

// TestHookRelay_NeverLogsSocketOrToken 红线自检（票面验收）：记录条目的路
// 径上，stderr 与审计回调里搜不到地址与令牌值；写审计失败只走 stderr 一行
// （票 67 口径）。
func TestHookRelay_NeverLogsSocketOrToken(t *testing.T) {
	inside := t.TempDir()
	inboxDir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// stop 的回应带顶层 decision=block：走到 hook.instruction_delivered
		// 的审计缝（失败路径的审计不经缝，见 hookrelay.go）。
		_, _ = w.Write([]byte(`{"decision":"block"}`))
	}))
	t.Cleanup(srv.Close)
	cfgPath, _ := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")

	var auditCalls []string
	code, _, stderr := runRelayForInbox(t, cfgPath, "stop", inside, "sid-69i", inboxDir,
		envLookup(map[string]string{inboxSocketEnv: relayTestSocket, inboxTokenEnv: relayTestToken}),
		func(in *relayInput) {
			in.Audit = func(cfg relayConfig, action, detail, reason string) error {
				auditCalls = append(auditCalls, action+"|"+detail+"|"+reason)
				return errors.New("审计盘已满")
			}
		})
	require.Equal(t, 0, code)
	assert.Contains(t, stderr, "写审计失败", "审计失败只走 stderr 一行")
	assert.NotContains(t, stderr, relayTestSocket, "地址不进 stderr")
	assert.NotContains(t, stderr, relayTestToken, "令牌不进 stderr")
	for _, call := range auditCalls {
		assert.NotContains(t, call, relayTestSocket)
		assert.NotContains(t, call, relayTestToken)
	}
}

// runRelayForInbox 是收件箱用例的共用执行器：喂 cwd 与会话键，可加 mutate
// 改 relayInput（审计缝等）；返回退出码与 stdout/stderr 内容。
func runRelayForInbox(t *testing.T, cfgPath, event, cwd, sessionID, inboxDir string, getenv func(string) string, mutate ...func(*relayInput)) (code int, stdout, stderr string) {
	t.Helper()
	var out, errBuf strings.Builder
	in := relayInput{
		Args:     relayArgs(cfgPath, event),
		Stdin:    strings.NewReader(hookInputJSON(t, map[string]any{"cwd": cwd, "session_id": sessionID})),
		Stdout:   &out,
		Stderr:   &errBuf,
		Getenv:   getenv,
		InboxDir: inboxDir,
	}
	for _, m := range mutate {
		m(&in)
	}
	code = runHookRelay(in)
	return code, out.String(), errBuf.String()
}
