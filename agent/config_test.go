// 配置装配的用例（票 02）：默认值、YAML 缺省、flags 覆盖、必填校验。
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func TestLoadConfig_FlagsAndDefaults(t *testing.T) {
	cfg, err := loadConfig("", Config{
		Server:      "https://hermes.example.com",
		Token:       "hermes_a_b",
		Folders:     []string{`C:/w`},
		MaxSessions: 5,
		ClaudePath:  `C:/bin/claude.exe`,
	})
	require.NoError(t, err)
	assert.Equal(t, "https://hermes.example.com", cfg.Server)
	assert.Equal(t, "hermes_a_b", cfg.Token)
	assert.Equal(t, []string{`C:/w`}, cfg.Folders)
	assert.Equal(t, 5, cfg.MaxSessions)
	assert.Equal(t, `C:/bin/claude.exe`, cfg.ClaudePath)
}

func TestLoadConfig_YAMLAsDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	require.NoError(t, os.WriteFile(path, []byte(
		"server: https://yaml.example.com\ntoken: hermes_yaml\nfolders:\n  - C:/yaml\nmax_sessions: 2\n"),
		0o600))

	// flags 只覆盖给出的项，其余吃 YAML。
	cfg, err := loadConfig(path, Config{Server: "https://flag.example.com"})
	require.NoError(t, err)
	assert.Equal(t, "https://flag.example.com", cfg.Server, "flags 优先于 YAML")
	assert.Equal(t, "hermes_yaml", cfg.Token)
	assert.Equal(t, []string{"C:/yaml"}, cfg.Folders)
	assert.Equal(t, 2, cfg.MaxSessions)

	// 全走 YAML。
	cfg, err = loadConfig(path, Config{})
	require.NoError(t, err)
	assert.Equal(t, "https://yaml.example.com", cfg.Server)
}

func TestLoadConfig_RequiredFields(t *testing.T) {
	_, err := loadConfig("", Config{Token: "t"})
	require.Error(t, err, "缺 server 应报错")
	_, err = loadConfig("", Config{Server: "https://x"})
	require.Error(t, err, "缺 token 应报错")
}

// TestLoadConfig_ExampleTemplate 钉住 etc/agent.example.yaml（票 29）：模板
// 必须能被真实加载器原样解析，且全部键与 Config/SecurityConfig 的 yaml 标签
// 对齐。路径用 runtime.Caller 从仓库根定位（测试工作目录是 agent/）。
func TestLoadConfig_ExampleTemplate(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	path := filepath.Join(filepath.Dir(file), "..", "etc", "agent.example.yaml")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("模板不可达（%v），跳过", err)
	}

	// 1) 真实加载器解析：模板里的 server/token 是示例值，这里用占位覆盖，
	//    确保断言不依赖具体示例内容。
	cfg, err := loadConfig(path, Config{Server: "wss://placeholder.invalid", Token: "hermes_placeholder"})
	require.NoError(t, err)
	assert.Equal(t, SecurityModeStandard, cfg.Security.Mode)
	assert.Equal(t, SecurityRedAsk, cfg.Security.Red)
	assert.Equal(t, SecuritySignAll, cfg.Security.RequireSigned)
	assert.Equal(t, SecurityLocalDeny, cfg.Security.WhenLocalActive)
	assert.Equal(t, DefaultMaxSessions, cfg.MaxSessions)
	assert.Equal(t, DefaultMaxMessagesPerHour, cfg.Security.MaxMessagesPerHour)
	assert.Equal(t, DefaultTranscriptWatchInterval, cfg.Security.TranscriptWatchInterval)
	assert.Equal(t, DefaultAlwaysAsk, cfg.Security.AlwaysAsk)

	// 2) 严格键名校验：KnownFields 让拼错或已删除的键直接报错——yaml.v3 默认
	//    会静默忽略未知键，只靠上面按值断言会漏掉空值键；这条钉住“模板与
	//    加载器结构永远同步”。
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	dec := yaml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))))
	dec.KnownFields(true)
	var strict Config
	require.NoError(t, dec.Decode(&strict), "模板含加载器不认识的键")
}

func TestLoadConfig_Defaults(t *testing.T) {
	cfg, err := loadConfig("", Config{Server: "https://x", Token: "t"})
	require.NoError(t, err)
	assert.Equal(t, DefaultMaxSessions, cfg.MaxSessions)
	assert.Equal(t, DefaultClaudePath, cfg.ClaudePath)
	// 票 24：未配置 security 段时签名门禁由 Resolved 落默认 all（安全默认：
	// 未配对设备的远程指令进不来）。
	assert.Equal(t, SecuritySignAll, cfg.Security.Resolved().RequireSigned)
}

// TestLoadConfig_TranscriptWatchInterval 票 33：监视间隔 YAML 未写落默认
// 5s；显式配置按 duration 解析；负数保留（关闭监视的逃生门）。
func TestLoadConfig_TranscriptWatchInterval(t *testing.T) {
	// 未写该键：默认 5s。
	cfg, err := loadConfig("", Config{Server: "https://x", Token: "t"})
	require.NoError(t, err)
	assert.Equal(t, DefaultTranscriptWatchInterval, cfg.Security.TranscriptWatchInterval)

	// 显式配置：duration 字面量解析。
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	require.NoError(t, os.WriteFile(path, []byte(
		"server: https://x\ntoken: t\nsecurity:\n  transcript_watch_interval: 250ms\n"), 0o600))
	cfg, err = loadConfig(path, Config{})
	require.NoError(t, err)
	assert.Equal(t, 250*time.Millisecond, cfg.Security.TranscriptWatchInterval)

	// 负数：关闭监视的逃生门，原样保留。
	require.NoError(t, os.WriteFile(path, []byte(
		"server: https://x\ntoken: t\nsecurity:\n  transcript_watch_interval: -1s\n"), 0o600))
	cfg, err = loadConfig(path, Config{})
	require.NoError(t, err)
	assert.Equal(t, -time.Second, cfg.Security.TranscriptWatchInterval)
}

// TestLoadConfig_TranscriptWatchProbation 票 40：外部行判定的观察期 YAML
// 未写落默认 15s；显式配置按 duration 解析（零值/负数 = 不设观察期，测试
// 直连逃生门——loadConfig 只补零值）。
func TestLoadConfig_TranscriptWatchProbation(t *testing.T) {
	// 未写该键：默认 15s。
	cfg, err := loadConfig("", Config{Server: "https://x", Token: "t"})
	require.NoError(t, err)
	assert.Equal(t, DefaultTranscriptWatchProbation, cfg.Security.TranscriptWatchProbation)

	// 显式配置：duration 字面量解析。
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	require.NoError(t, os.WriteFile(path, []byte(
		"server: https://x\ntoken: t\nsecurity:\n  transcript_watch_probation: 2s\n"), 0o600))
	cfg, err = loadConfig(path, Config{})
	require.NoError(t, err)
	assert.Equal(t, 2*time.Second, cfg.Security.TranscriptWatchProbation)
}

// TestLoadConfig_IdleExitMinutes 票 75：sessions.idle_exit_minutes 未写落
// 默认 10；显式 0 = 关闭该功能（保持常驻）；负数按 0 处理（同样关闭——
// 不值得为“关掉一个已关闭的功能”拒绝启动整台代理）。
func TestLoadConfig_IdleExitMinutes(t *testing.T) {
	// 未写该键：默认 10。
	cfg, err := loadConfig("", Config{Server: "https://x", Token: "t"})
	require.NoError(t, err)
	assert.Equal(t, DefaultIdleExitMinutes, cfg.Sessions.IdleExitMinutes)

	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	write := func(body string) {
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	// 显式 0：关闭该功能（默认值先落、YAML 覆盖——0 不是“未配置”）。
	write("server: https://x\ntoken: t\nsessions:\n  idle_exit_minutes: 0\n")
	cfg, err = loadConfig(path, Config{})
	require.NoError(t, err)
	assert.Equal(t, 0, cfg.Sessions.IdleExitMinutes, "显式 0 = 关闭空闲退场")

	// 显式正值：按分钟生效。
	write("server: https://x\ntoken: t\nsessions:\n  idle_exit_minutes: 3\n")
	cfg, err = loadConfig(path, Config{})
	require.NoError(t, err)
	assert.Equal(t, 3, cfg.Sessions.IdleExitMinutes)

	// 负数：按 0 处理（关闭）。
	write("server: https://x\ntoken: t\nsessions:\n  idle_exit_minutes: -5\n")
	cfg, err = loadConfig(path, Config{})
	require.NoError(t, err)
	assert.Equal(t, 0, cfg.Sessions.IdleExitMinutes, "负数按 0 处理（关闭）")
}

// TestDecodeConfig_HooksSection 票 66：hooks.token 与 hooks.token_file 解析；
// loadRelayConfig 只要求 server，不要求代理 Token；loadConfig 行为不变。
func TestDecodeConfig_HooksSection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	require.NoError(t, os.WriteFile(path, []byte(
		"server: https://x\nfolders:\n  - C:/work\nhooks:\n  token: hermes_hooks\n  token_file: C:/cfg/hooks_token\n"), 0o600))

	cfg, err := loadRelayConfig(path)
	require.NoError(t, err, "loadRelayConfig 不要求代理 Token")
	assert.Equal(t, "https://x", cfg.Server)
	assert.Equal(t, []string{"C:/work"}, cfg.Folders)
	assert.Equal(t, HooksConfig{Token: "hermes_hooks", TokenFile: "C:/cfg/hooks_token"}, cfg.Hooks)

	_, err = loadConfig(path, Config{})
	require.Error(t, err, "loadConfig 仍要求代理 Token")
	assert.Contains(t, err.Error(), "Token")

	// decodeConfig 不做必填校验、落默认值。
	decoded, err := decodeConfig(path)
	require.NoError(t, err)
	assert.Equal(t, DefaultMaxSessions, decoded.MaxSessions)
	assert.Equal(t, DefaultClaudePath, decoded.ClaudePath)

	// loadRelayConfig 仍要求 server。
	require.NoError(t, os.WriteFile(path, []byte("token: hermes_agent\n"), 0o600))
	_, err = loadRelayConfig(path)
	require.Error(t, err)
}

// TestDecodeConfig_ParseErrorHidesRawValue 票 66 审查项 6：类型不对时
// yaml 库的错误文本可能原样带上值（例如接入码）；报错只能给行号/键名。
func TestDecodeConfig_ParseErrorHidesRawValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	require.NoError(t, os.WriteFile(path, []byte(
		"server: https://x\nmax_sessions: super_secret_value\n"), 0o600))
	_, err := decodeConfig(path)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "super_secret_value", "错误信息不得带出原始值")
	assert.Contains(t, err.Error(), "行", "给出错行号即可")

	_, err = loadRelayConfig(path)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "super_secret_value")
}
