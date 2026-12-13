// 配置装配的用例（票 02）：默认值、YAML 缺省、flags 覆盖、必填校验。
package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func TestLoadConfig_Defaults(t *testing.T) {
	cfg, err := loadConfig("", Config{Server: "https://x", Token: "t"})
	require.NoError(t, err)
	assert.Equal(t, DefaultMaxSessions, cfg.MaxSessions)
	assert.Equal(t, DefaultClaudePath, cfg.ClaudePath)
	// 票 24：未配置 security 段时签名门禁由 Resolved 落默认 all（安全默认：
	// 未配对设备的远程指令进不来）。
	assert.Equal(t, SecuritySignAll, cfg.Security.Resolved().RequireSigned)
}
