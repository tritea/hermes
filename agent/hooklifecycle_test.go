// hook 随远程助手启停的用例（票 69）：--hooks add/remove 与首次询问都按配
// 置记录意愿；旧形状三种迁移；启动加回只在"同意 + 接入码在 + 条目不是最新"
// 时写并备份一份；已是最新不写不备份；退出撤除只删本配置的条目；status 显
// 示运行锁状态。全部经 hooksTestEnv 的 HOME/CLAUDE_CONFIG_DIR 隔离。
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// lifecycleEnvFor 在既有 hooksTestEnv 之上构造 A、B 两份配置（多实例用例）。
func lifecycleEnvFor(t *testing.T, base *hooksTestEnv, name string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"server":  "https://hermes.example.com",
		"folders": []string{base.workdir},
		"hooks":   map[string]any{"token": "hermes_hooks_secret"},
	})
	require.NoError(t, err)
	cfgPath := filepath.Join(t.TempDir(), name, "agent.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(cfgPath), 0o700))
	require.NoError(t, os.WriteFile(cfgPath, raw, 0o600))
	return cfgPath
}

// readChoiceFor 读 v2 意愿记录里某个配置的条目。
func readChoiceFor(t *testing.T, choiceFile, cfgPath string) (hooksChoice, bool) {
	t.Helper()
	raw, err := os.ReadFile(choiceFile)
	require.NoError(t, err)
	var file struct {
		Configs map[string]hooksChoice `json:"configs"`
	}
	require.NoError(t, json.Unmarshal(raw, &file))
	c, ok := file.Configs[normalizeConfigPath(cfgPath)]
	return c, ok
}

// TestHooksAdd_RecordsChoicePerConfig add 记 added 按配置分键；另一份配置
// 没有记录；取消不记。
func TestHooksAdd_RecordsChoicePerConfig(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	cfgB := lifecycleEnvFor(t, env, "agent-b.yaml")

	var stdout, stderr strings.Builder
	require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))
	got, ok := readChoiceFor(t, env.choiceFile, env.cfgPath)
	require.True(t, ok, "本配置记了 added")
	assert.Equal(t, "added", got.Choice)
	_, ok = readChoiceFor(t, env.choiceFile, cfgB)
	assert.False(t, ok, "别的配置没有记录")

	// 取消不记。
	stdout.Reset()
	require.Equal(t, 0, runHooksSwitch(env.switchInput("remove", true, false), strings.NewReader("n\n"), &stdout, &stderr))
	got, ok = readChoiceFor(t, env.choiceFile, env.cfgPath)
	require.True(t, ok)
	assert.Equal(t, "added", got.Choice, "取消路径不改记录")
}

// TestHooksRemove_RecordsDeclined remove 真删了记 declined；没有可删的不记。
func TestHooksRemove_RecordsDeclined(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	var stdout, stderr strings.Builder
	require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))

	// 先删一次（没有可删之外的路径不会到这里——add 刚写过）。
	require.Equal(t, 0, runHooksSwitch(env.switchInput("remove", true, false), strings.NewReader("y\n"), &stdout, &stderr))
	got, ok := readChoiceFor(t, env.choiceFile, env.cfgPath)
	require.True(t, ok)
	assert.Equal(t, "declined", got.Choice)

	// 再 remove：没有可删的条目 → 记录保持 declined、不动文件。
	stdout.Reset()
	require.Equal(t, 0, runHooksSwitch(env.switchInput("remove", true, false), strings.NewReader("y\n"), &stdout, &stderr))
	got, ok = readChoiceFor(t, env.choiceFile, env.cfgPath)
	require.True(t, ok)
	assert.Equal(t, "declined", got.Choice)
}

// TestReadHooksChoice_LegacyShape 票 66 旧形状的三种迁移：declined → 当本
// 配置不同意；added 且设置文件里有本配置条目 → 当本配置同意；added 但没有
// 本配置条目 → 当没记录。
func TestReadHooksChoice_LegacyShape(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	writeLegacy := func(choice string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(env.choiceFile), 0o700))
		raw, err := json.Marshal(map[string]string{"choice": choice, "at": "2026-12-19T00:00:00Z"})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(env.choiceFile, raw, 0o600))
	}

	t.Run("declined 迁移为不同意", func(t *testing.T) {
		writeLegacy("declined")
		got, ok := readHooksChoice(env.cfgPath, os.Getenv)
		require.True(t, ok)
		assert.Equal(t, "declined", got.Choice)
	})

	t.Run("added 且有本配置条目迁移为同意", func(t *testing.T) {
		writeLegacy("added")
		var stdout, stderr strings.Builder
		require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))
		got, ok := readHooksChoice(env.cfgPath, os.Getenv)
		require.True(t, ok)
		assert.Equal(t, "added", got.Choice)
	})

	t.Run("added 但没有本配置条目当没记录", func(t *testing.T) {
		// 同一台电脑上另一份配置的条目不算（条目按配置区分）。
		otherCfg := lifecycleEnvFor(t, env, "agent-legacy.yaml")
		doc := mergeOurHooks(map[string]json.RawMessage{}, mustOurHookEntries(t, env.exePath, otherCfg), otherCfg)
		require.NoError(t, os.WriteFile(env.settings, mustJSON(doc), 0o600))
		writeLegacy("added")
		_, ok := readHooksChoice(env.cfgPath, os.Getenv)
		assert.False(t, ok, "旧记录 added 不覆盖别的配置")
	})
}

// lifecycleInput 按 env 构造加回/撤除的入参。
func lifecycleInput(t *testing.T, env *hooksTestEnv, cfgPath string) hooksLifecycleInput {
	t.Helper()
	return hooksLifecycleInput{
		ConfigPath: cfgPath,
		Config:     mustRelayConfig(t, cfgPath),
		Exe:        env.exePath,
		Getenv:     os.Getenv,
	}
}

// TestRestoreHooksOnStart_Consented 意愿 added 时的加回：条目缺失 → 加上
// 并备份一份；已是最新 → 不写、不备份；接入码缺失 → 不加。
func TestRestoreHooksOnStart_Consented(t *testing.T) {
	t.Run("条目缺失：加上并备份一份", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		// 预置一份用户的设置文件：加回才有东西可备份。
		require.NoError(t, os.WriteFile(env.settings, []byte(`{"env":{"A":"1"}}`), 0o600))
		var stdout, stderr strings.Builder
		require.False(t, restoreHooksOnStart(lifecycleInput(t, env, env.cfgPath), &stdout, &stderr), "没有意愿记录时不加")
		assert.Empty(t, env.backupFiles(t))

		// 记录 added（模拟此前 --hooks add 或首次询问答 y）。
		require.NoError(t, writeHooksChoice("added", env.cfgPath))
		stdout.Reset()
		require.True(t, restoreHooksOnStart(lifecycleInput(t, env, env.cfgPath), &stdout, &stderr))
		doc := env.readSettings(t)
		assert.Len(t, eventHookEntries(t, hooksOf(t, doc), "Stop"), 1)
		assert.Len(t, env.backupFiles(t), 1, "加回前备份一份")
	})

	t.Run("已是最新：不写不备份", func(t *testing.T) {
		env := newHooksTestEnv(t, "hermes_hooks_secret")
		require.NoError(t, os.WriteFile(env.settings, []byte(`{"env":{"A":"1"}}`), 0o600))
		var stdout, stderr strings.Builder
		require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))
		assert.Len(t, env.backupFiles(t), 1, "前置：add 写过一次")
		stdout.Reset()
		require.False(t, restoreHooksOnStart(lifecycleInput(t, env, env.cfgPath), &stdout, &stderr))
		assert.Len(t, env.backupFiles(t), 1, "幂等命中不产生新备份")
	})

	t.Run("接入码缺失：不加", func(t *testing.T) {
		env := newHooksTestEnv(t, "")
		require.NoError(t, writeHooksChoice("added", env.cfgPath))
		var stdout, stderr strings.Builder
		require.False(t, restoreHooksOnStart(lifecycleInput(t, env, env.cfgPath), &stdout, &stderr))
		_, err := os.Stat(env.settings)
		assert.True(t, os.IsNotExist(err), "没有接入码不写设置文件")
		assert.Contains(t, stderr.String(), "接入码")
	})
}

// TestRestoreHooksOnStart_ExistingEntriesAsConsent 意愿没记录但设置文件里
// 已有本配置条目（票 66 时期手工 add 留下的）→ 视为同意、补记 added、不再
// 问（这里不问，直接加回缺失的条目）。
func TestRestoreHooksOnStart_ExistingEntriesAsConsent(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	var stdout, stderr strings.Builder
	require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))
	// 手工删掉意愿记录（模拟票 66 时期：有条目、没记录）。
	require.NoError(t, os.Remove(env.choiceFile))
	_, ok := readHooksChoice(env.cfgPath, os.Getenv)
	require.False(t, ok)

	// 用换过位置的 exe 调加回（条目因此不是最新）→ 真写并补记同意。
	moved := filepath.Join(t.TempDir(), "bin", "hermes-agent.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(moved), 0o700))
	require.NoError(t, os.WriteFile(moved, []byte("stub"), 0o700))
	in := lifecycleInput(t, env, env.cfgPath)
	in.Exe = moved
	stdout.Reset()
	require.True(t, restoreHooksOnStart(in, &stdout, &stderr))
	got, ok := readChoiceFor(t, env.choiceFile, env.cfgPath)
	require.True(t, ok)
	assert.Equal(t, "added", got.Choice, "视为同意并补记")
}

// TestRemoveHooksOnExit_OnlySameConfig A、B 各四条 → A 的退出只删 A 的四
// 条，B 的条目原样。
func TestRemoveHooksOnExit_OnlySameConfig(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	cfgA := env.cfgPath
	cfgB := lifecycleEnvFor(t, env, "agent-b.yaml")
	// 注意文件名必须是 hermes-agent(.exe)（条目识别按文件名）；换目录模拟
	// 第二个实例。
	exeB := filepath.Join(t.TempDir(), "bin-b", "hermes-agent.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(exeB), 0o700))
	require.NoError(t, os.WriteFile(exeB, []byte("stub"), 0o700))

	var stdout, stderr strings.Builder
	require.Equal(t, 0, runHooksSwitch(env.switchInput("add", false, true), strings.NewReader(""), &stdout, &stderr))
	inB := env.switchInput("add", false, true)
	inB.ConfigPath = cfgB
	inB.Exe = exeB
	require.Equal(t, 0, runHooksSwitch(inB, strings.NewReader(""), &stdout, &stderr))
	require.Len(t, eventHookEntries(t, hooksOf(t, env.readSettings(t)), "Stop"), 2, "前置：A、B 各一条 Stop")

	inA := lifecycleInput(t, env, cfgA)
	require.True(t, removeHooksOnExit(inA, &stderr))
	doc := env.readSettings(t)
	entries := eventHookEntries(t, hooksOf(t, doc), "Stop")
	require.Len(t, entries, 1, "只剩 B 的条目")
	assert.Contains(t, entries[0]["command"], filepath.ToSlash(exeB))

	// B 的退出删掉自己的：hooks 键消失。
	stderr.Reset()
	require.True(t, removeHooksOnExit(lifecycleInput(t, env, cfgB), &stderr))
	_, hasHooks := env.readSettings(t)["hooks"]
	assert.False(t, hasHooks)
}

// TestHooksStatus_ShowsLockState status 的运行状态一行跟随真实锁：锁被持有
// → 运行中；释放 → 未运行。
func TestHooksStatus_ShowsLockState(t *testing.T) {
	env := newHooksTestEnv(t, "hermes_hooks_secret")
	lockDir := DefaultRunLockDir()
	require.NoError(t, os.MkdirAll(lockDir, 0o700))
	t.Cleanup(func() { _ = os.RemoveAll(lockDir) })

	lock, err := AcquireRunLock(env.cfgPath, lockDir)
	require.NoError(t, err)

	var stdout, stderr strings.Builder
	require.Equal(t, 0, runHooksSwitch(env.switchInput("status", false, false), strings.NewReader(""), &stdout, &stderr))
	assert.Contains(t, stdout.String(), "运行状态: 运行中")

	lock.Release()
	stdout.Reset()
	require.Equal(t, 0, runHooksSwitch(env.switchInput("status", false, false), strings.NewReader(""), &stdout, &stderr))
	assert.Contains(t, stdout.String(), "运行状态: 未运行")
}
