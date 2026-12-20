// 转发 hook 的用例（票 66）：三道判断（环境标记、允许的文件夹、其余转发）、
// 请求形态与回应原样带回、失败放行并落审计。全部用临时目录与 httptest 服务器。
package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// writeRelayTestConfig 写一份转发 hook 用的 agent.yaml，返回路径与审计路径。
func writeRelayTestConfig(t *testing.T, server string, folders []string, token string) (cfgPath, auditPath string) {
	t.Helper()
	dir := t.TempDir()
	auditPath = filepath.Join(dir, "audit.jsonl")
	hooks := map[string]any{}
	if token != "" {
		hooks["token"] = token
	}
	data := map[string]any{
		"server":   server,
		"folders":  folders,
		"security": map[string]any{"audit_log": auditPath},
		"hooks":    hooks,
	}
	raw, err := yaml.Marshal(data)
	require.NoError(t, err)
	cfgPath = filepath.Join(dir, "agent.yaml")
	require.NoError(t, os.WriteFile(cfgPath, raw, 0o600))
	return cfgPath, auditPath
}

// hookInputJSON 拼 hook 输入的 JSON（cwd 按 JSON 转义）。
func hookInputJSON(t *testing.T, fields map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	return string(raw)
}

// relayArgs 构造 hook 子命令参数（主进程的旗标解析之后传入的形态）。
func relayArgs(cfgPath, event string) []string {
	return []string{"--config", cfgPath, "hook", event}
}

// envLookup 把 map 包装成 Getenv。
func envLookup(env map[string]string) func(string) string {
	return func(k string) string { return env[k] }
}

// readAuditLog 读审计文件条目（文件不存在返回 nil）。
func readAuditLog(t *testing.T, path string) []AuditEntry {
	t.Helper()
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var out []AuditEntry
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var e AuditEntry
		require.NoError(t, json.Unmarshal([]byte(line), &e), "审计行必须是合法 JSON: %s", line)
		out = append(out, e)
	}
	return out
}

func TestHookRelay_OutsideFolderSendsNothing(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	inside := t.TempDir()
	outside := t.TempDir()
	cfgPath, auditPath := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")

	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:   relayArgs(cfgPath, "stop"),
		Stdin:  strings.NewReader(hookInputJSON(t, map[string]any{"cwd": outside, "session_id": "s"})),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: envLookup(nil),
	})
	assert.Equal(t, 0, code)
	assert.Empty(t, stdout.String(), "范围外 stdout 必须为空")
	assert.Zero(t, hits.Load(), "范围外不联网")
	assert.Empty(t, readAuditLog(t, auditPath), "范围外不落审计")
}

func TestHookRelay_AgentProcessSkipped(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	inside := t.TempDir()
	cfgPath, auditPath := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")

	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:   relayArgs(cfgPath, "stop"),
		Stdin:  strings.NewReader(hookInputJSON(t, map[string]any{"cwd": inside, "session_id": "s"})),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: envLookup(map[string]string{hookSessionEnv: "1"}),
	})
	assert.Equal(t, 0, code)
	assert.Empty(t, stdout.String())
	assert.Zero(t, hits.Load(), "代理自己的进程不转发")
	assert.Empty(t, readAuditLog(t, auditPath), "跳过不落审计")
}

func TestHookRelay_ForwardsVerbatim(t *testing.T) {
	events := []struct {
		arg      string
		response string
	}{
		{"user-prompt-submit", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"hello"}}`},
		{"permission-request", `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`},
		{"stop", `{"decision":"block","reason":"continue"}`},
		{"session-end", `{}`},
	}
	for _, tc := range events {
		t.Run(tc.arg, func(t *testing.T) {
			inside := t.TempDir()
			// 请求体带前后空白：必须逐字节转发。
			body := "  " + hookInputJSON(t, map[string]any{
				"cwd": inside, "session_id": "s-1", "hook_event_name": "Stop",
			}) + "\n"

			var gotMethod, gotPath, gotAuth, gotCT, gotUA string
			var gotBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				gotAuth = r.Header.Get("Authorization")
				gotCT = r.Header.Get("Content-Type")
				gotUA = r.Header.Get("User-Agent")
				gotBody, _ = io.ReadAll(r.Body)
				_, _ = w.Write([]byte(tc.response))
			}))
			defer srv.Close()

			cfgPath, _ := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")
			var stdout, stderr strings.Builder
			code := runHookRelay(relayInput{
				Args:   relayArgs(cfgPath, tc.arg),
				Stdin:  strings.NewReader(body),
				Stdout: &stdout,
				Stderr: &stderr,
				Getenv: envLookup(nil),
			})
			assert.Equal(t, 0, code)
			assert.Equal(t, http.MethodPost, gotMethod)
			assert.Equal(t, "/api/v1/hooks/"+tc.arg, gotPath)
			assert.Equal(t, "Bearer hermes_x", gotAuth)
			assert.Equal(t, "application/json", gotCT)
			assert.Equal(t, "hermes-agent/"+agentVersion, gotUA)
			assert.Equal(t, body, string(gotBody), "请求体与 stdin 逐字节相同")
			assert.Equal(t, tc.response, stdout.String(), "回应原样写 stdout")
		})
	}
}

func TestHookRelay_FailureIsEmptyAndAudited(t *testing.T) {
	inside := t.TempDir()
	input := hookInputJSON(t, map[string]any{"cwd": inside, "session_id": "s"})

	t.Run("unreachable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		deadURL := srv.URL
		srv.Close()
		cfgPath, auditPath := writeRelayTestConfig(t, deadURL, []string{inside}, "hermes_x")
		var stdout, stderr strings.Builder
		code := runHookRelay(relayInput{
			Args: relayArgs(cfgPath, "stop"), Stdin: strings.NewReader(input),
			Stdout: &stdout, Stderr: &stderr, Getenv: envLookup(nil),
		})
		assert.Equal(t, 0, code)
		assert.Empty(t, stdout.String())
		entries := readAuditLog(t, auditPath)
		require.Len(t, entries, 1)
		assert.Equal(t, "hook.relay_failed", entries[0].Action)
		assert.Equal(t, "stop", entries[0].Detail)
		assert.Equal(t, "unreachable", entries[0].Reason)
		raw, _ := os.ReadFile(auditPath)
		assert.NotContains(t, string(raw), "hermes_x", "审计不含接入码")
	})

	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(400 * time.Millisecond)
			_, _ = w.Write([]byte(`{}`))
		}))
		defer srv.Close()
		cfgPath, auditPath := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")
		var stdout, stderr strings.Builder
		code := runHookRelay(relayInput{
			Args: relayArgs(cfgPath, "stop"), Stdin: strings.NewReader(input),
			Stdout: &stdout, Stderr: &stderr, Getenv: envLookup(nil),
			Timeout: 50 * time.Millisecond,
		})
		assert.Equal(t, 0, code)
		assert.Empty(t, stdout.String())
		entries := readAuditLog(t, auditPath)
		require.Len(t, entries, 1)
		assert.Equal(t, "hook.relay_failed", entries[0].Action)
		assert.Equal(t, "timeout", entries[0].Reason)
	})

	t.Run("status_500", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()
		cfgPath, auditPath := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")
		var stdout, stderr strings.Builder
		code := runHookRelay(relayInput{
			Args: relayArgs(cfgPath, "stop"), Stdin: strings.NewReader(input),
			Stdout: &stdout, Stderr: &stderr, Getenv: envLookup(nil),
		})
		assert.Equal(t, 0, code)
		assert.Empty(t, stdout.String())
		entries := readAuditLog(t, auditPath)
		require.Len(t, entries, 1)
		assert.Equal(t, "status_500", entries[0].Reason)
	})

	for _, body := range []string{`[1,2]`, `"text"`, `not json`, `null`, `{} extra`} {
		t.Run("bad_response_"+body, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			cfgPath, auditPath := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")
			var stdout, stderr strings.Builder
			code := runHookRelay(relayInput{
				Args: relayArgs(cfgPath, "stop"), Stdin: strings.NewReader(input),
				Stdout: &stdout, Stderr: &stderr, Getenv: envLookup(nil),
			})
			assert.Equal(t, 0, code)
			assert.Empty(t, stdout.String())
			entries := readAuditLog(t, auditPath)
			require.Len(t, entries, 1)
			assert.Equal(t, "bad_response", entries[0].Reason)
		})
	}
}

func TestHookRelay_CWDFallbackToProjectDir(t *testing.T) {
	inside := t.TempDir()
	outside := t.TempDir()
	noCWD := hookInputJSON(t, map[string]any{"session_id": "s"})

	cases := []struct {
		name string
		env  map[string]string
		want int32
	}{
		{"在内", map[string]string{"CLAUDE_PROJECT_DIR": inside}, 1},
		{"在外", map[string]string{"CLAUDE_PROJECT_DIR": outside}, 0},
		{"两者皆无", map[string]string{}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			cfgPath, auditPath := writeRelayTestConfig(t, srv.URL, []string{inside}, "hermes_x")
			var stdout, stderr strings.Builder
			code := runHookRelay(relayInput{
				Args: relayArgs(cfgPath, "user-prompt-submit"), Stdin: strings.NewReader(noCWD),
				Stdout: &stdout, Stderr: &stderr, Getenv: envLookup(tc.env),
			})
			assert.Equal(t, 0, code)
			assert.Equal(t, tc.want, hits.Load())
			if tc.want == 0 {
				assert.Empty(t, stdout.String())
				assert.Empty(t, readAuditLog(t, auditPath))
			} else {
				assert.Equal(t, `{}`, stdout.String())
			}
		})
	}
}

func TestHookRelay_ServerURLOrths(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"wss://h/p", "https://h/p/api/v1/hooks"},
		{"ws://localhost/p/", "http://localhost/p/api/v1/hooks"},
		{"https://h", "https://h/api/v1/hooks"},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080/api/v1/hooks"},
		{"wss://h/p", "https://h/p/api/v1/hooks"},
	} {
		got, err := hookBaseURL(tc.in)
		require.NoError(t, err, "in=%s", tc.in)
		assert.Equal(t, tc.want, got)
	}
	for _, bad := range []string{"http://example.com", "ws://example.com", "ftp://x"} {
		_, err := hookBaseURL(bad)
		require.Error(t, err, "in=%s", bad)
	}

	inside := t.TempDir()
	cfgPath, auditPath := writeRelayTestConfig(t, "http://example.com", []string{inside}, "hermes_x")
	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:   relayArgs(cfgPath, "stop"),
		Stdin:  strings.NewReader(hookInputJSON(t, map[string]any{"cwd": inside})),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: envLookup(nil),
	})
	assert.Equal(t, 0, code)
	assert.Empty(t, stdout.String())
	entries := readAuditLog(t, auditPath)
	require.Len(t, entries, 1)
	assert.Equal(t, "unreachable", entries[0].Reason)
}

func TestHookRelay_AlwaysExitZero(t *testing.T) {
	inside := t.TempDir()
	cfgPath, _ := writeRelayTestConfig(t, "http://127.0.0.1:1", []string{inside}, "hermes_x")
	input := hookInputJSON(t, map[string]any{"cwd": inside})

	cases := []struct {
		name  string
		args  []string
		stdin string
	}{
		{"未知事件", relayArgs(cfgPath, "bogus"), input},
		{"空事件", []string{"--config", cfgPath, "hook"}, input},
		{"空 stdin", relayArgs(cfgPath, "stop"), ""},
		{"空白 stdin", relayArgs(cfgPath, "stop"), " \n"},
		{"坏 JSON", relayArgs(cfgPath, "stop"), "{"},
		{"缺 --config", []string{"hook", "stop"}, input},
		{"配置不存在", relayArgs(filepath.Join(t.TempDir(), "none.yaml"), "stop"), input},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runHookRelay(relayInput{
				Args: tc.args, Stdin: strings.NewReader(tc.stdin),
				Stdout: &stdout, Stderr: &stderr, Getenv: envLookup(nil),
			})
			assert.Equal(t, 0, code)
			assert.Empty(t, stdout.String())
		})
	}
}

// TestHookRelay_PanicRecovered 票 66 审查项 3：hook 子命令分支发生 panic
// 时写 stderr 一行、不写 stdout、退出码仍为 0（PermissionRequest 的退出码
// 2 会被当成拦截）。
func TestHookRelay_PanicRecovered(t *testing.T) {
	inside := t.TempDir()
	cfgPath, _ := writeRelayTestConfig(t, "http://127.0.0.1:1", []string{inside}, "hermes_x")
	input := hookInputJSON(t, map[string]any{"cwd": inside})
	var stdout, stderr strings.Builder
	code := runHookRelayGuarded(relayInput{
		Args:   relayArgs(cfgPath, "stop"),
		Stdin:  strings.NewReader(input),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: func(string) string { panic("boom") },
	})
	assert.Equal(t, 0, code)
	assert.Empty(t, stdout.String(), "panic 时不写 stdout")
	assert.Contains(t, stderr.String(), "boom")
}

// TestHookRelay_RedirectIsFailure 票 66 审查项 4：不跟随重定向（避免同主机
// https→http 把接入码明文带出去），3xx 按失败处理并落审计。
func TestHookRelay_RedirectIsFailure(t *testing.T) {
	inside := t.TempDir()
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/api/v1/hooks/stop", http.StatusFound)
	}))
	defer redirector.Close()

	cfgPath, auditPath := writeRelayTestConfig(t, redirector.URL, []string{inside}, "hermes_x")
	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:   relayArgs(cfgPath, "stop"),
		Stdin:  strings.NewReader(hookInputJSON(t, map[string]any{"cwd": inside})),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: envLookup(nil),
	})
	assert.Equal(t, 0, code)
	assert.Empty(t, stdout.String())
	assert.Zero(t, targetHits.Load(), "不跟随重定向")
	entries := readAuditLog(t, auditPath)
	require.Len(t, entries, 1)
	assert.Equal(t, "hook.relay_failed", entries[0].Action)
	assert.Equal(t, "status_302", entries[0].Reason)
}

// TestHookRelay_RelativePathsResolveAgainstConfigDir 票 66 审查项 5：
// hooks.token_file 与 security.audit_log 的相对路径按 agent.yaml 所在目录
// 解析，不依赖转发进程的当前目录（对话的项目目录）。
func TestHookRelay_RelativePathsResolveAgainstConfigDir(t *testing.T) {
	cfgDir := t.TempDir()
	inside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(cfgDir, "hooks_token"), []byte("hermes_rel_token\n"), 0o600))

	var hits atomic.Int32
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotAuth = r.Header.Get("Authorization")
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	raw, err := yaml.Marshal(map[string]any{
		"server":   srv.URL,
		"folders":  []string{inside},
		"security": map[string]any{"audit_log": "rel-audit-out.jsonl"},
		"hooks":    map[string]any{"token_file": "hooks_token"},
	})
	require.NoError(t, err)
	cfgPath := filepath.Join(cfgDir, "agent.yaml")
	require.NoError(t, os.WriteFile(cfgPath, raw, 0o600))
	// 修复前会按进程当前目录写审计：失败路径上清掉残留。
	t.Cleanup(func() { _ = os.Remove(absPath("rel-audit-out.jsonl")) })

	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:   relayArgs(cfgPath, "stop"),
		Stdin:  strings.NewReader(hookInputJSON(t, map[string]any{"cwd": inside})),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: envLookup(nil),
	})
	assert.Equal(t, 0, code)
	assert.Equal(t, int32(1), hits.Load(), "相对 token_file 按配置目录读到接入码")
	assert.Equal(t, "Bearer hermes_rel_token", gotAuth)
	entries := readAuditLog(t, filepath.Join(cfgDir, "rel-audit-out.jsonl"))
	require.Len(t, entries, 1, "相对 audit_log 写进配置目录")
	assert.Equal(t, "status_500", entries[0].Reason)
}

// TestHookRelay_RelativeAuditWithInlineToken 单独钉住 audit_log 的相对路径解析。
func TestHookRelay_RelativeAuditWithInlineToken(t *testing.T) {
	cfgDir := t.TempDir()
	inside := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	raw, err := yaml.Marshal(map[string]any{
		"server":   srv.URL,
		"folders":  []string{inside},
		"security": map[string]any{"audit_log": "rel-audit-inline.jsonl"},
		"hooks":    map[string]any{"token": "hermes_inline"},
	})
	require.NoError(t, err)
	cfgPath := filepath.Join(cfgDir, "agent.yaml")
	require.NoError(t, os.WriteFile(cfgPath, raw, 0o600))
	t.Cleanup(func() { _ = os.Remove(absPath("rel-audit-inline.jsonl")) })

	var stdout, stderr strings.Builder
	code := runHookRelay(relayInput{
		Args:   relayArgs(cfgPath, "stop"),
		Stdin:  strings.NewReader(hookInputJSON(t, map[string]any{"cwd": inside})),
		Stdout: &stdout,
		Stderr: &stderr,
		Getenv: envLookup(nil),
	})
	assert.Equal(t, 0, code)
	entries := readAuditLog(t, filepath.Join(cfgDir, "rel-audit-inline.jsonl"))
	require.Len(t, entries, 1)
	assert.Equal(t, "status_500", entries[0].Reason)
}
