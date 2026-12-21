// --hooks add|remove|status 与第一次启动询问的用例（票 66）。全部只碰临时目录。
package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// hooksTestEnv 准备隔离环境：HOME/USERPROFILE、CLAUDE_CONFIG_DIR 与一份配置。
type hooksTestEnv struct {
	home       string
	claudeDir  string
	workdir    string
	cfgPath    string
	exePath    string
	settings   string
	backupDir  string
	tokenFile  string
	choiceFile string
}

func newHooksTestEnv(t *testing.T, token string) *hooksTestEnv {
	t.Helper()
	home := t.TempDir()
	claudeDir := t.TempDir()
	workdir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)

	cfgDir := t.TempDir()
	hooks := map[string]any{}
	if token != "" {
		hooks["token"] = token
	}
	raw, err := yaml.Marshal(map[string]any{
		"server":  "https://hermes.example.com",
		"folders": []string{workdir},
		"hooks":   hooks,
	})
	require.NoError(t, err)
	cfgPath := filepath.Join(cfgDir, "agent.yaml")
	require.NoError(t, os.WriteFile(cfgPath, raw, 0o600))

	// 一个存在的可执行文件占位（add/status 不要求真 exe，status 查它在不在）。
	exePath := filepath.Join(t.TempDir(), "hermes-agent.exe")
	require.NoError(t, os.WriteFile(exePath, []byte("stub"), 0o700))

	return &hooksTestEnv{
		home:       home,
		claudeDir:  claudeDir,
		workdir:    workdir,
		cfgPath:    cfgPath,
		exePath:    exePath,
		settings:   filepath.Join(claudeDir, "settings.json"),
		backupDir:  filepath.Join(home, agentConfigDirName, "backups"),
		tokenFile:  filepath.Join(home, agentConfigDirName, "hooks_token"),
		choiceFile: filepath.Join(home, agentConfigDirName, "hooks_setup.json"),
	}
}

func (e *hooksTestEnv) switchInput(action string, interactive, yes bool) hooksSwitchInput {
	return hooksSwitchInput{
		Action:      action,
		ConfigPath:  e.cfgPath,
		Yes:         yes,
		Getenv:      os.Getenv,
		Exe:         e.exePath,
		Interactive: interactive,
	}
}

func (e *hooksTestEnv) readSettings(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(e.settings)
	require.NoError(t, err)
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &doc))
	return doc
}

func (e *hooksTestEnv) backupFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(e.backupDir)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var out []string
	for _, ent := range entries {
		out = append(out, ent.Name())
	}
	return out
}

func TestHooksAdd_InteractiveConfirms(t *testing.T) {
	original := []byte(`{"env":{"A":"1"},"permissions":{"allow":["Bash(ls)"]}}`)

	t.Run("输入 y 写入", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		require.NoError(t, os.WriteFile(env.settings, original, 0o600))
		var stdout, stderr strings.Builder
		code := runHooksSwitch(env.switchInput("add", true, false), strings.NewReader("y\n"), &stdout, &stderr)
		assert.Equal(t, 0, code, "stderr=%s", stderr.String())
		doc := env.readSettings(t)
		assert.JSONEq(t, `{"A":"1"}`, string(doc["env"]))
		hooks := hooksOf(t, doc)
		require.NotNil(t, hooks)
		assert.Len(t, eventHookEntries(t, hooks, "Stop"), 1)
		assert.Len(t, env.backupFiles(t), 1, "写前有备份")
		// 确认前打印了要加的条目，接入码不出现。
		assert.Contains(t, stdout.String(), "--config")
		assert.NotContains(t, stdout.String()+stderr.String(), "hermes_hooks_secret")
	})

	for _, input := range []string{"n\n", "", "no\n"} {
		t.Run("取消_"+input, func(t *testing.T) {
			env := newHooksTestEnv(t, "hermes_hooks_secret")
			require.NoError(t, os.WriteFile(env.settings, original, 0o600))
			var stdout, stderr strings.Builder
			code := runHooksSwitch(env.switchInput("add", true, false), strings.NewReader(input), &stdout, &stderr)
			assert.Equal(t, 0, code, "取消退出 0")
			got, err := os.ReadFile(env.settings)
			require.NoError(t, err)
			assert.Equal(t, original, got, "取消不动文件")
			assert.Empty(t, env.backupFiles(t))
		})
	}
}

func TestHooksAdd_NonInteractiveNeedsYes(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	original := []byte(`{"env":{"A":"1"}}`)
	require.NoError(t, os.WriteFile(env.settings, original, 0o600))

	var stdout, stderr strings.Builder
	code := runHooksSwitch(env.switchInput("add", false, false), strings.NewReader(""), &stdout, &stderr)
	assert.Equal(t, 2, code, "非交互缺 --yes 退出 2")
	got, _ := os.ReadFile(env.settings)
	assert.Equal(t, original, got)
	assert.Contains(t, stdout.String()+stderr.String(), "--yes")

	stdout.Reset()
	stderr.Reset()
	code = runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr)
	assert.Equal(t, 0, code, "stderr=%s", stderr.String())
	doc := env.readSettings(t)
	assert.Len(t, eventHookEntries(t, hooksOf(t, doc), "Stop"), 1)
}

func TestHooksAdd_WithoutTokenRefuses(t *testing.T) {
	env := newHooksTestEnv(t, "")
	original := []byte(`{"env":{"A":"1"}}`)
	require.NoError(t, os.WriteFile(env.settings, original, 0o600))

	var stdout, stderr strings.Builder
	code := runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr)
	assert.Equal(t, 2, code, "没有接入码不写条目")
	assert.Contains(t, stderr.String(), "hooks")
	got, _ := os.ReadFile(env.settings)
	assert.Equal(t, original, got)
}

func TestHooksAdd_InteractivePastesTokenTo0600File(t *testing.T) {
	env := newHooksTestEnv(t, "")
	var stdout, stderr strings.Builder
	code := runHooksSwitch(env.switchInput("add", true, false),
		strings.NewReader("hermes_pasted_token\ny\n"), &stdout, &stderr)
	assert.Equal(t, 0, code, "stderr=%s", stderr.String())

	raw, err := os.ReadFile(env.tokenFile)
	require.NoError(t, err)
	assert.Equal(t, "hermes_pasted_token", strings.TrimSpace(string(raw)))
	if runtime.GOOS != "windows" {
		info, err := os.Stat(env.tokenFile)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "接入码文件 0600")
	}
	settingsRaw, err := os.ReadFile(env.settings)
	require.NoError(t, err)
	doc := env.readSettings(t)
	assert.Len(t, eventHookEntries(t, hooksOf(t, doc), "Stop"), 1)
	assert.NotContains(t, string(settingsRaw), "hermes_pasted_token", "接入码不进设置文件")
	assert.NotContains(t, stdout.String()+stderr.String(), "hermes_pasted_token", "接入码不打印")
}

func TestHooksAdd_InteractiveRejectsBadTokenPrefix(t *testing.T) {
	env := newHooksTestEnv(t, "")
	var stdout, stderr strings.Builder
	code := runHooksSwitch(env.switchInput("add", true, false),
		strings.NewReader("not_hermes\ny\n"), &stdout, &stderr)
	assert.Equal(t, 2, code)
	_, err := os.Stat(env.tokenFile)
	assert.True(t, os.IsNotExist(err), "非法接入码不落盘")
	_, err = os.Stat(env.settings)
	assert.True(t, os.IsNotExist(err), "没有接入码不写条目")
}

func TestHooksAdd_NonStrictJSONPrintsManualConfig(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	original := []byte("{\n  // comment\n  \"env\": {}\n}\n")
	require.NoError(t, os.WriteFile(env.settings, original, 0o600))

	var stdout, stderr strings.Builder
	code := runHooksSwitch(env.switchInput("add", true, false), strings.NewReader("y\n"), &stdout, &stderr)
	assert.Equal(t, 2, code)
	got, _ := os.ReadFile(env.settings)
	assert.Equal(t, original, got, "不是严格 JSON 不硬改")
	for _, event := range []string{"UserPromptSubmit", "PermissionRequest", "Stop", "SessionEnd"} {
		assert.Contains(t, stdout.String(), event, "打印四条配置供手工粘贴")
	}
	assert.Contains(t, stdout.String(), "hermes-agent")
	assert.Empty(t, env.backupFiles(t))
}

func TestHooksRemove_RemovesOnlyOurs(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	original := `{
  "env": {"A": "1"},
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "user-hook"}]}],
    "Stop": [{"hooks": [{"type": "command", "command": "user-stop-hook"}]}]
  }
}`
	require.NoError(t, os.WriteFile(env.settings, []byte(original), 0o600))

	// 先加（非交互 --yes），再移除（交互确认 y）。
	var stdout, stderr strings.Builder
	require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))
	stdout.Reset()
	stderr.Reset()
	code := runHooksSwitch(env.switchInput("remove", true, false), strings.NewReader("y\n"), &stdout, &stderr)
	require.Equal(t, 0, code, "stderr=%s", stderr.String())

	doc := env.readSettings(t)
	hooks := hooksOf(t, doc)
	require.NotNil(t, hooks)
	assert.Len(t, eventHookEntries(t, hooks, "PreToolUse"), 1)
	assert.Len(t, eventHookEntries(t, hooks, "Stop"), 1)
	assert.Equal(t, "user-stop-hook", eventHookEntries(t, hooks, "Stop")[0]["command"])
	for _, event := range []string{"UserPromptSubmit", "PermissionRequest", "SessionEnd"} {
		_, exists := hooks[event]
		assert.False(t, exists, "删空的事件键应移除：%s", event)
	}
	assert.JSONEq(t, `{"A":"1"}`, string(doc["env"]))
	assert.Len(t, env.backupFiles(t), 2, "加与删各备份一次")
}

func TestHooksStatus_ReportsState(t *testing.T) {
	t.Run("未加且没有接入码", func(t *testing.T) {
		env := newHooksTestEnv(t, "")
		var stdout, stderr strings.Builder
		code := runHooksSwitch(env.switchInput("status", false, false), strings.NewReader(""), &stdout, &stderr)
		require.Equal(t, 0, code)
		lines := strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n")
		require.Len(t, lines, 5, "status 输出五行（票 69 起多一行运行状态）：%s", stdout.String())
		assert.Contains(t, lines[0], "未加")
		assert.Contains(t, lines[1], "未配置")
		assert.Contains(t, lines[2], "接入码: 未配置")
		assert.Contains(t, lines[3], env.workdir)
		assert.Contains(t, lines[4], "运行状态: 未运行")
	})

	t.Run("已加且一致", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		var stdout, stderr strings.Builder
		require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))
		stdout.Reset()
		code := runHooksSwitch(env.switchInput("status", false, false), strings.NewReader(""), &stdout, &stderr)
		require.Equal(t, 0, code)
		out := stdout.String()
		assert.Contains(t, out, "已加")
		assert.Contains(t, out, "可执行文件: ")
		assert.Contains(t, out, "存在")
		assert.NotContains(t, out, "路径已变")
		assert.Contains(t, out, "接入码: 已配置（来源：agent.yaml）")
		assert.Contains(t, out, env.workdir)
		assert.NotContains(t, out, "hermes_hooks_secret", "status 不打印接入码")
	})

	t.Run("路径已变", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		var stdout, stderr strings.Builder
		require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))
		otherExe := filepath.Join(t.TempDir(), "hermes-agent.exe")
		require.NoError(t, os.WriteFile(otherExe, []byte("stub"), 0o700))
		in := env.switchInput("status", false, false)
		in.Exe = otherExe
		stdout.Reset()
		code := runHooksSwitch(in, strings.NewReader(""), &stdout, &stderr)
		require.Equal(t, 0, code)
		assert.Contains(t, stdout.String(), "路径已变，重跑 add")
	})

	t.Run("可执行文件不在", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		in := env.switchInput("add", false, true)
		in.Exe = filepath.Join(t.TempDir(), "missing", "hermes-agent.exe")
		var stdout, stderr strings.Builder
		require.Equal(t, 0, runHooksSwitch(in, strings.NewReader(""), &stdout, &stderr))
		in.Action = "status"
		stdout.Reset()
		require.Equal(t, 0, runHooksSwitch(in, strings.NewReader(""), &stdout, &stderr))
		assert.Contains(t, stdout.String(), "不存在")
	})

	t.Run("接入码来自文件", func(t *testing.T) {
		env := newHooksTestEnv(t, "")
		require.NoError(t, os.MkdirAll(filepath.Dir(env.tokenFile), 0o700))
		require.NoError(t, os.WriteFile(env.tokenFile, []byte("hermes_from_file\n"), 0o600))
		var stdout, stderr strings.Builder
		code := runHooksSwitch(env.switchInput("status", false, false), strings.NewReader(""), &stdout, &stderr)
		require.Equal(t, 0, code)
		assert.Contains(t, stdout.String(), "已配置（来源：文件")
		assert.NotContains(t, stdout.String(), "hermes_from_file")
	})

	t.Run("缺 --config", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		in := env.switchInput("status", false, false)
		in.ConfigPath = ""
		var stdout, stderr strings.Builder
		code := runHooksSwitch(in, strings.NewReader(""), &stdout, &stderr)
		assert.Equal(t, 2, code)
	})
}

func TestPromptHooksSetup_AsksOnce(t *testing.T) {
	t.Run("答 N 记 declined 且不再问", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		in := hooksSetupInput{
			ConfigPath: env.cfgPath, Config: mustRelayConfig(t, env.cfgPath),
			Exe: env.exePath, Getenv: os.Getenv, Interactive: true,
		}
		var stdout, stderr strings.Builder
		asked := promptHooksSetup(in, strings.NewReader("n\n"), &stdout, &stderr)
		assert.True(t, asked)
		assert.Contains(t, stdout.String(), "要不要")
		raw, err := os.ReadFile(env.choiceFile)
		require.NoError(t, err)
		var file struct {
			Configs map[string]hooksChoice `json:"configs"`
		}
		require.NoError(t, json.Unmarshal(raw, &file))
		assert.Equal(t, "declined", file.Configs[normalizeConfigPath(env.cfgPath)].Choice, "declined 按配置分键")
		_, err = os.Stat(env.settings)
		assert.True(t, os.IsNotExist(err), "答 N 不写设置")

		// 第二次启动不再问。
		stdout.Reset()
		stderr.Reset()
		asked = promptHooksSetup(in, strings.NewReader("y\n"), &stdout, &stderr)
		assert.False(t, asked)
		assert.NotContains(t, stdout.String(), "要不要")
		_, err = os.Stat(env.settings)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("设置里已有条目不问", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		var addOut, addErr strings.Builder
		// 票 69：--hooks add 真写了就记 added（按配置分键）——启动据此知道
		// 该加回，不再问。
		require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &addOut, &addErr))
		in := hooksSetupInput{
			ConfigPath: env.cfgPath, Config: mustRelayConfig(t, env.cfgPath),
			Exe: env.exePath, Getenv: os.Getenv, Interactive: true,
		}
		var stdout, stderr strings.Builder
		asked := promptHooksSetup(in, strings.NewReader(""), &stdout, &stderr)
		assert.False(t, asked)
		assert.NotContains(t, stdout.String(), "要不要")
		_, err := os.Stat(env.choiceFile)
		assert.NoError(t, err, "add 已按配置记录 added")
	})

	t.Run("答 y 后确认写入并记 added", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		in := hooksSetupInput{
			ConfigPath: env.cfgPath, Config: mustRelayConfig(t, env.cfgPath),
			Exe: env.exePath, Getenv: os.Getenv, Interactive: true,
		}
		var stdout, stderr strings.Builder
		asked := promptHooksSetup(in, strings.NewReader("y\ny\n"), &stdout, &stderr)
		assert.True(t, asked)
		doc := env.readSettings(t)
		assert.Len(t, eventHookEntries(t, hooksOf(t, doc), "Stop"), 1)
		raw, err := os.ReadFile(env.choiceFile)
		require.NoError(t, err)
		var file struct {
			Configs map[string]hooksChoice `json:"configs"`
		}
		require.NoError(t, json.Unmarshal(raw, &file))
		assert.Equal(t, "added", file.Configs[normalizeConfigPath(env.cfgPath)].Choice, "added 按配置分键")
	})

	t.Run("取消不写记录下次再问", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		in := hooksSetupInput{
			ConfigPath: env.cfgPath, Config: mustRelayConfig(t, env.cfgPath),
			Exe: env.exePath, Getenv: os.Getenv, Interactive: true,
		}
		var stdout, stderr strings.Builder
		asked := promptHooksSetup(in, strings.NewReader("y\nn\n"), &stdout, &stderr)
		assert.True(t, asked)
		_, err := os.Stat(env.choiceFile)
		assert.True(t, os.IsNotExist(err), "确认步取消不写记录")
		_, err = os.Stat(env.settings)
		assert.True(t, os.IsNotExist(err))
	})
}

func TestPromptHooksSetup_NonInteractivePrintsHintOnly(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	in := hooksSetupInput{
		ConfigPath: env.cfgPath, Config: mustRelayConfig(t, env.cfgPath),
		Exe: env.exePath, Getenv: os.Getenv, Interactive: false,
	}
	var stdout, stderr strings.Builder
	asked := promptHooksSetup(in, strings.NewReader("y\n"), &stdout, &stderr)
	assert.False(t, asked)
	assert.Contains(t, stdout.String(), "--hooks add")
	assert.NotContains(t, stdout.String(), "要不要")
	_, err := os.Stat(env.choiceFile)
	assert.True(t, os.IsNotExist(err), "非交互不写记录")
	_, err = os.Stat(env.settings)
	assert.True(t, os.IsNotExist(err))
}

func mustRelayConfig(t *testing.T, path string) Config {
	t.Helper()
	cfg, err := loadRelayConfig(path)
	require.NoError(t, err)
	return cfg
}

// TestHooksAdd_CancelAfterTokenPromptWritesNothing 票 66 审查项 1：粘贴的
// 接入码在用户确认通过后才保存；取消（n/回车/EOF）或设置文件不是严格
// JSON 时不写 hooks_token。
func TestHooksAdd_CancelAfterTokenPromptWritesNothing(t *testing.T) {
	cases := []struct {
		name     string
		settings string
		input    string
		wantCode int
	}{
		{"答 n", `{"env":{}}`, "hermes_pasted_token\nn\n", 0},
		{"直接回车", `{"env":{}}`, "hermes_pasted_token\n\n", 0},
		{"确认处 EOF", `{"env":{}}`, "hermes_pasted_token\n", 0},
		{"设置不是严格 JSON", "{\n  // comment\n}\n", "hermes_pasted_token\ny\n", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newHooksTestEnv(t, "")
			require.NoError(t, os.WriteFile(env.settings, []byte(tc.settings), 0o600))
			var stdout, stderr strings.Builder
			code := runHooksSwitch(env.switchInput("add", true, false), strings.NewReader(tc.input), &stdout, &stderr)
			assert.Equal(t, tc.wantCode, code)
			_, err := os.Stat(env.tokenFile)
			assert.True(t, os.IsNotExist(err), "取消路径不落盘接入码")
			got, err := os.ReadFile(env.settings)
			require.NoError(t, err)
			assert.Equal(t, tc.settings, string(got), "设置文件不动")
		})
	}
}

// TestPromptHooksSetup_TimesOutWithoutRecord 票 66 审查项 2：第一次启动的
// 询问有 30 秒时限（测试注入短时限）；超时按没有回答处理——不写记录、
// 只打印提示、继续启动。
func TestPromptHooksSetup_TimesOutWithoutRecord(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	in := hooksSetupInput{
		ConfigPath: env.cfgPath, Config: mustRelayConfig(t, env.cfgPath),
		Exe: env.exePath, Getenv: os.Getenv, Interactive: true,
		PromptTimeout: 50 * time.Millisecond,
	}
	var stdout, stderr strings.Builder
	start := time.Now()
	asked := promptHooksSetup(in, pr, &stdout, &stderr)
	elapsed := time.Since(start)
	_ = pw.Close()
	assert.False(t, asked)
	assert.Less(t, elapsed, 2*time.Second, "超时应按时返回，不无限等待")
	assert.Contains(t, stdout.String(), "--hooks add", "超时只打印那句提示")
	_, err := os.Stat(env.choiceFile)
	assert.True(t, os.IsNotExist(err), "超时不写选择记录")
	_, err = os.Stat(env.settings)
	assert.True(t, os.IsNotExist(err))
}

// TestHooksAdd_UnsupportedShapePrintsManualConfig 票 66 审查项 7(a)：
// hooks 不是对象/事件不是数组时走手工粘贴退路，退出码 2、不动文件。
func TestHooksAdd_UnsupportedShapePrintsManualConfig(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	original := `{"env":{"A":"1"},"hooks":{"Stop":{"not":"array"}}}`
	require.NoError(t, os.WriteFile(env.settings, []byte(original), 0o600))
	var stdout, stderr strings.Builder
	code := runHooksSwitch(env.switchInput("add", true, false), strings.NewReader("y\n"), &stdout, &stderr)
	assert.Equal(t, 2, code)
	got, _ := os.ReadFile(env.settings)
	assert.Equal(t, original, string(got), "结构不支持不硬改")
	for _, event := range []string{"UserPromptSubmit", "PermissionRequest", "Stop", "SessionEnd"} {
		assert.Contains(t, stdout.String(), event)
	}
	assert.Empty(t, env.backupFiles(t))
}

// TestHooksAdd_RefusesDoubleQuoteInPath 票 66 E2E 修复第 4 条：路径含双引号
// 拒绝写入并说明原因，不写设置文件，也不保存粘贴的接入码。
func TestHooksAdd_RefusesDoubleQuoteInPath(t *testing.T) {
	env := newHooksTestEnv(t, "")
	original := []byte(`{"env":{"A":"1"}}`)
	require.NoError(t, os.WriteFile(env.settings, original, 0o600))
	in := env.switchInput("add", true, false)
	in.Exe = `C:/we"ird/hermes-agent.exe`
	var stdout, stderr strings.Builder
	code := runHooksSwitch(in, strings.NewReader("hermes_pasted_token\ny\n"), &stdout, &stderr)
	assert.Equal(t, 2, code)
	assert.Contains(t, stderr.String(), "双引号")
	got, _ := os.ReadFile(env.settings)
	assert.Equal(t, original, got, "拒绝写入时不动设置文件")
	_, err := os.Stat(env.tokenFile)
	assert.True(t, os.IsNotExist(err), "拒绝写入时不保存接入码")
}

// TestHooksStatus_SamePathIgnoresCaseAndSlash 票 66 E2E 修复第 3 条：路径
// 比较忽略斜杠方向与大小写。
func TestHooksStatus_SamePathIgnoresCaseAndSlash(t *testing.T) {
	assert.True(t, samePath(`C:\Tools\Hermes-Agent.exe`, "c:/tools/hermes-agent.exe"))
	assert.True(t, samePath("/opt/HERMES-AGENT", "/opt/hermes-agent"))
	assert.False(t, samePath("/opt/hermes-agent", "/opt/other/hermes-agent"))
}
