// 设置文件的合并、移除、排版与原子写的用例（票 66）。全部只碰临时目录。
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testHookExe  = `C:/tools/hermes-agent.exe`
	testHookCfg  = `C:/cfg/agent.yaml`
	testHookExe2 = `D:/moved/hermes-agent.exe`
)

// mustOurHookEntries 构造四个事件的条目（测试辅助）。
func mustOurHookEntries(t *testing.T, exe, cfg string) map[string]json.RawMessage {
	t.Helper()
	m, err := ourHookEntries(exe, cfg)
	require.NoError(t, err)
	return m
}

// hooksOf 取文档里的 hooks 事件对象。
func hooksOf(t *testing.T, doc map[string]json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	raw, ok := doc["hooks"]
	if !ok {
		return nil
	}
	var hooks map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &hooks))
	return hooks
}

// eventHookEntries 取某个事件数组里所有 hook 条目的（按组展开）对象。
func eventHookEntries(t *testing.T, hooks map[string]json.RawMessage, event string) []map[string]interface{} {
	t.Helper()
	raw, ok := hooks[event]
	if !ok {
		return nil
	}
	var groups []struct {
		Hooks []map[string]interface{} `json:"hooks"`
	}
	require.NoError(t, json.Unmarshal(raw, &groups))
	var out []map[string]interface{}
	for _, g := range groups {
		out = append(out, g.Hooks...)
	}
	return out
}

func TestMergeOurHooks_AddsToExistingFile(t *testing.T) {
	original := `{
  "env": {"FOO": "bar"},
  "permissions": {"allow": ["Bash(ls)"]},
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "user-hook"}]}]
  }
}`
	doc, err := parseSettingsFile([]byte(original))
	require.NoError(t, err)
	out := mergeOurHooks(doc, mustOurHookEntries(t, testHookExe, testHookCfg), testHookCfg)
	encoded := encodeSettings(out)

	// 其余键语义不变（解析对比）。
	reparsed, err := parseSettingsFile(encoded)
	require.NoError(t, err)
	assert.JSONEq(t, `{"FOO":"bar"}`, string(reparsed["env"]))
	assert.JSONEq(t, `{"allow":["Bash(ls)"]}`, string(reparsed["permissions"]))

	hooks := hooksOf(t, reparsed)
	require.NotNil(t, hooks)
	// 用户的 PreToolUse 仍在。
	assert.Len(t, eventHookEntries(t, hooks, "PreToolUse"), 1)
	for _, event := range []string{"UserPromptSubmit", "PermissionRequest", "Stop", "SessionEnd"} {
		assert.Len(t, eventHookEntries(t, hooks, event), 1, "事件 %s 应有自己的条目", event)
	}
	// 排版为两空格缩进。
	assert.Contains(t, string(encoded), "\n  \"")
	// 事件名与参数映射。
	stop := eventHookEntries(t, hooks, "Stop")[0]
	assert.Equal(t, "command", stop["type"])
	assert.Equal(t, `"C:/tools/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook stop`, stop["command"])
	_, hasArgs := stop["args"]
	assert.False(t, hasArgs, "单条命令字符串形态不再写 args")
	assert.Equal(t, float64(660), stop["timeout"])
	ups := eventHookEntries(t, hooks, "UserPromptSubmit")[0]
	assert.Equal(t, `"C:/tools/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook user-prompt-submit`, ups["command"])
	_, hasTimeout := ups["timeout"]
	assert.False(t, hasTimeout, "UserPromptSubmit 不写 timeout")
	sessionEnd := eventHookEntries(t, hooks, "SessionEnd")[0]
	assert.Equal(t, `"C:/tools/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook session-end`, sessionEnd["command"])
	assert.Equal(t, float64(5), sessionEnd["timeout"])
}

func TestMergeOurHooks_IsUpsert(t *testing.T) {
	doc, err := parseSettingsFile([]byte(`{"env":{"A":"1"}}`))
	require.NoError(t, err)
	once := mergeOurHooks(doc, mustOurHookEntries(t, testHookExe, testHookCfg), testHookCfg)
	twice := mergeOurHooks(once, mustOurHookEntries(t, testHookExe, testHookCfg), testHookCfg)
	hooks := hooksOf(t, twice)
	for _, event := range []string{"UserPromptSubmit", "PermissionRequest", "Stop", "SessionEnd"} {
		assert.Len(t, eventHookEntries(t, hooks, event), 1, "重复加不重复：%s", event)
	}

	// 可执行文件挪了位置：旧条目被替换。
	moved := mergeOurHooks(twice, mustOurHookEntries(t, testHookExe2, testHookCfg), testHookCfg)
	hooks = hooksOf(t, moved)
	for _, event := range []string{"UserPromptSubmit", "PermissionRequest", "Stop", "SessionEnd"} {
		entries := eventHookEntries(t, hooks, event)
		require.Len(t, entries, 1)
		assert.Contains(t, entries[0]["command"], `"D:/moved/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook `, "旧 exe 的条目应被替换：%s", event)
	}
}

func TestRemoveOurHooks_OnlyOurs(t *testing.T) {
	original := `{
  "env": {"A": "1"},
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "user-hook"}]}],
    "Stop": [
      {"hooks": [{"type": "command", "command": "\"/opt/bin/hermes-agent\" --config \"C:/cfg/agent.yaml\" hook stop"}]},
      {"hooks": [{"type": "command", "command": "user-stop-hook"}]}
    ]
  }
}`
	doc, err := parseSettingsFile([]byte(original))
	require.NoError(t, err)
	out := removeOurHooks(doc, testHookCfg)
	hooks := hooksOf(t, out)
	require.NotNil(t, hooks, "还有用户的 PreToolUse，hooks 键应保留")
	assert.Len(t, eventHookEntries(t, hooks, "PreToolUse"), 1)
	stop := eventHookEntries(t, hooks, "Stop")
	require.Len(t, stop, 1, "只删自己的条目")
	assert.Equal(t, "user-stop-hook", stop[0]["command"])
	assert.JSONEq(t, `{"A":"1"}`, string(out["env"]))

	// 删空的被移除：只有自己的条目时 hooks 键整个消失。
	onlyOurs := mergeOurHooks(map[string]json.RawMessage{}, mustOurHookEntries(t, testHookExe, testHookCfg), testHookCfg)
	cleaned := removeOurHooks(onlyOurs, testHookCfg)
	_, hasHooks := cleaned["hooks"]
	assert.False(t, hasHooks, "删空的 hooks 对象不留在文件里")
}

func TestParseSettings_RejectsComments(t *testing.T) {
	for _, bad := range []string{
		`{"env": {} // comment` + "\n" + `}`,
		`{"env": {},}`,
		`{"env": {`, // 截断
		`[]`,
		`null`,
		`{"a": 1} trailing`,
	} {
		_, err := parseSettingsFile([]byte(bad))
		require.Error(t, err, "不是严格 JSON 对象应报错：%q", bad)
	}
	doc, err := parseSettingsFile([]byte(`{"n": 12345678901234567890}`))
	require.NoError(t, err)
	assert.Contains(t, string(encodeSettings(doc)), "12345678901234567890", "数字字面量保真")
}

func TestSettingsPath_PrefersConfigDir(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	assert.Equal(t, filepath.Join(dir, "settings.json"), settingsPath(os.Getenv))

	t.Setenv("CLAUDE_CONFIG_DIR", "")
	assert.Equal(t, filepath.Join(home, ".claude", "settings.json"), settingsPath(os.Getenv))
}

func TestApplySettingsPlan_BackupsThenWritesAtomically(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "claude-config")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, "settings.json")
	original := []byte("{\n  \"env\": {\"A\": \"1\"}\n}\n")
	require.NoError(t, os.WriteFile(path, original, 0o600))
	backupDir := filepath.Join(base, "does", "not", "exist")

	plan, err := planSettingsChange(path, "add", testHookExe, testHookCfg, backupDir)
	require.NoError(t, err)
	require.NoError(t, applySettingsPlan(plan, backupDir))

	// 备份内容 == 原件、0600。
	backupRaw, err := os.ReadFile(plan.BackupPath)
	require.NoError(t, err)
	assert.Equal(t, original, backupRaw)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(plan.BackupPath)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "备份只属主可读写")
		dirInfo, err := os.Stat(backupDir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm(), "备份目录 0700")
	}
	// 文件内容 == 计划。
	written, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, plan.NewRaw, written)
	assert.Contains(t, string(written), `"Stop"`)
	// 没有留下临时文件。
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1)

	// 目录不存在时建目录 + 新建只含 hooks 的文件。
	freshDir := filepath.Join(base, "fresh", "dir")
	freshPath := filepath.Join(freshDir, "settings.json")
	freshPlan, err := planSettingsChange(freshPath, "add", testHookExe, testHookCfg, backupDir)
	require.NoError(t, err)
	require.False(t, freshPlan.OldExists)
	require.NoError(t, applySettingsPlan(freshPlan, backupDir))
	raw, err := os.ReadFile(freshPath)
	require.NoError(t, err)
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &doc))
	assert.Len(t, doc, 1, "新建文件只含 hooks")
	assert.Contains(t, doc, "hooks")
}

func TestApplySettingsPlan_StrictJSONError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	require.NoError(t, os.WriteFile(path, []byte("{\n  // comment\n}"), 0o600))
	_, err := planSettingsChange(path, "add", testHookExe, testHookCfg, filepath.Join(dir, "b"))
	require.Error(t, err)
	require.ErrorIs(t, err, errSettingsNotStrictJSON)
}

func TestApplySettingsPlan_BackupNamesUniqueWithinSecond(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "cfg")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"env":{}}`), 0o600))
	backupDir := filepath.Join(base, "backups")
	plan1, err := planSettingsChange(path, "add", testHookExe, testHookCfg, backupDir)
	require.NoError(t, err)
	require.NoError(t, applySettingsPlan(plan1, backupDir))
	plan2, err := planSettingsChange(path, "add", testHookExe, testHookCfg, backupDir)
	require.NoError(t, err)
	require.NoError(t, applySettingsPlan(plan2, backupDir))
	assert.NotEqual(t, plan1.BackupPath, plan2.BackupPath, "同一秒两次写的备份不互相覆盖")
	assert.True(t, strings.HasPrefix(filepath.Base(plan1.BackupPath), "claude-settings."))
}

// TestParseSettings_BOMAndNoHTMLEscaping 票 66 审查项 7(b)(c)：开头 BOM
// 先剥掉再解析；写出时不把 < > & 转义成 \u003c 形式。
func TestParseSettings_BOMAndNoHTMLEscaping(t *testing.T) {
	raw := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"env":{"CMD":"a<b&c>d"}}`)...)
	doc, err := parseSettingsFile(raw)
	require.NoError(t, err, "带 BOM 的严格 JSON 应能解析")
	out := string(encodeSettings(doc))
	assert.Contains(t, out, "a<b&c>d")
	assert.NotContains(t, out, `\u003c`)
	assert.NotContains(t, out, `\u0026`)
}

// TestApplySettingsPlan_UnsupportedShapeRejects 票 66 审查项 7(a)：hooks
// 不是对象、或某个事件不是数组时，不合并（不能覆盖用户内容），交给调用方
// 走手工粘贴退路。
func TestApplySettingsPlan_UnsupportedShapeRejects(t *testing.T) {
	for _, body := range []string{
		`{"hooks": []}`,
		`{"hooks": null}`,
		`{"hooks": {"Stop": {"not": "array"}}}`,
		`{"hooks": {"PreToolUse": null}}`,
		`{"hooks": {"Stop": "nope"}}`,
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, "settings.json")
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		_, err := planSettingsChange(path, "add", testHookExe, testHookCfg, filepath.Join(dir, "b"))
		require.Error(t, err, "body=%s", body)
		assert.ErrorIs(t, err, errSettingsUnsupportedShape, "body=%s", body)
		_, err = planSettingsChange(path, "remove", testHookExe, testHookCfg, filepath.Join(dir, "b"))
		require.ErrorIs(t, err, errSettingsUnsupportedShape, "remove body=%s", body)
	}
}

// TestHooks_IsOurHookEntry_MatchesShellCommandForm 票 66 E2E 修复：新形态是
// 单条命令字符串（引号包住可执行文件与配置路径），识别规则不能把用户
// 自己的相似 hook 认成 Hermes 的。
func TestHooks_IsOurHookEntry_MatchesShellCommandForm(t *testing.T) {
	mk := func(command string) map[string]json.RawMessage {
		raw, _ := json.Marshal(command)
		return map[string]json.RawMessage{
			"type":    json.RawMessage(`"command"`),
			"command": raw,
		}
	}
	for _, command := range []string{
		`"C:/bin/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook stop`,
		`"C:/bin/hermes-agent" --config "C:/cfg/agent.yaml" hook user-prompt-submit`,
		`  "/opt/tools/hermes-agent.exe" --config "/opt/agent.yaml" hook session-end  `,
	} {
		assert.True(t, isOurHookEntry(mk(command)), "应识别：%s", command)
	}
	for _, command := range []string{
		`C:/bin/hermes-agent.exe --config "C:/cfg/agent.yaml" hook stop`,
		`"C:/bin/hermes-agent-other.exe" --config "C:/cfg/agent.yaml" hook stop`,
		`"C:/bin/hermes-agent.exe" --config C:/cfg/agent.yaml hook stop`,
		`"C:/bin/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook Stop`,
		`"C:/bin/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook stop --extra`,
		`"C:/bin/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook stop; rm -rf /`,
		`"C:/bin/hermes-agent.exe" --config "" hook stop`,
		`hermes-agent hook stop`,
	} {
		assert.False(t, isOurHookEntry(mk(command)), "不应识别：%s", command)
	}
	// 旧 exec 形态（args 数组）不再识别。
	oldForm, _ := parseSettingsFile([]byte(`{"type":"command","command":"/opt/bin/hermes-agent","args":["hook","stop"]}`))
	assert.False(t, isOurHookEntry(oldForm), "旧 exec 形态不兼容")
	// 非 command 类型不识别。
	nonCommand := mk(`"C:/bin/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook stop`)
	nonCommand["type"] = json.RawMessage(`"prompt"`)
	assert.False(t, isOurHookEntry(nonCommand))
}

// TestHooks_OurHookEntryRejectsDoubleQuote 票 66 E2E 修复第 4 条：路径含
// 双引号时拒绝生成条目。
func TestHooks_OurHookEntryRejectsDoubleQuote(t *testing.T) {
	_, err := ourHookEntry(hookEvents[0], `C:/we"ird/hermes-agent.exe`, testHookCfg)
	require.Error(t, err)
	assert.ErrorIs(t, err, errHookPathHasQuote)
	_, err = ourHookEntry(hookEvents[0], testHookExe, `C:/we"ird/agent.yaml`)
	require.Error(t, err)
	assert.ErrorIs(t, err, errHookPathHasQuote)

	// 反斜杠路径写进条目时换成正斜杠并各自加双引号。
	entry, err := ourHookEntry(hookEvents[2], `C:\tools\hermes-agent.exe`, `C:\cfg\agent.yaml`)
	require.NoError(t, err)
	var obj struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	require.NoError(t, json.Unmarshal(entry, &obj))
	assert.Equal(t, "command", obj.Type)
	assert.Equal(t, `"C:/tools/hermes-agent.exe" --config "C:/cfg/agent.yaml" hook stop`, obj.Command)
	assert.Equal(t, 660, obj.Timeout)
}

// TestMergeOurHooks_LeavesOtherConfigAlone 票 69：条目按配置区分——配置 B
// 的 add 不替换配置 A 的条目，用户自己的条目也不动。
func TestMergeOurHooks_LeavesOtherConfigAlone(t *testing.T) {
	// 先有配置 A 的四条。
	docA := mergeOurHooks(map[string]json.RawMessage{}, mustOurHookEntries(t, testHookExe, testHookCfg), testHookCfg)
	// 配置 B 的 exe 与 cfg 都不同：add 之后 A 的四条原样、B 的四条并存。
	otherExe := `D:/elsewhere/hermes-agent.exe`
	otherCfg := `D:/elsewhere/agent.yaml`
	docBoth := mergeOurHooks(docA, mustOurHookEntries(t, otherExe, otherCfg), otherCfg)
	hooks := hooksOf(t, docBoth)
	for _, event := range []string{"UserPromptSubmit", "PermissionRequest", "Stop", "SessionEnd"} {
		entries := eventHookEntries(t, hooks, event)
		assert.Len(t, entries, 2, "事件 %s 应有 A、B 各一条", event)
	}
}

// TestRemoveOurHooks_OnlySameConfig 票 69：remove 只删 --config 相同的条目，
// 别的配置的 Hermes 条目与用户条目原样保留。
func TestRemoveOurHooks_OnlySameConfig(t *testing.T) {
	exeA, cfgA := `C:/tools/hermes-agent.exe`, `C:/cfg/agent.yaml`
	exeB, cfgB := `D:/moved/hermes-agent.exe`, `D:/cfg/agent.yaml`
	doc := mergeOurHooks(
		mergeOurHooks(map[string]json.RawMessage{}, mustOurHookEntries(t, exeA, cfgA), cfgA),
		mustOurHookEntries(t, exeB, cfgB), cfgB)
	out := removeOurHooks(doc, cfgA)
	hooks := hooksOf(t, out)
	for _, event := range []string{"UserPromptSubmit", "PermissionRequest", "Stop", "SessionEnd"} {
		entries := eventHookEntries(t, hooks, event)
		require.Len(t, entries, 1, "事件 %s 只剩 B 的一条", event)
		assert.Contains(t, entries[0]["command"], `"D:/moved/hermes-agent.exe"`)
	}
	// 再删 B 的：hooks 键整个消失。
	cleaned := removeOurHooks(out, cfgB)
	_, hasHooks := cleaned["hooks"]
	assert.False(t, hasHooks, "A、B 的条目都删空后 hooks 键不留下")
}

// TestOurEntriesUpToDate 加回的幂等判定（票 69 §0.5）：四个事件各有一条命
// 令串与 timeout 都相同的条目 → 最新；exe 变了、timeout 变了、缺条目都不是。
func TestOurEntriesUpToDate(t *testing.T) {
	doc := mergeOurHooks(map[string]json.RawMessage{}, mustOurHookEntries(t, testHookExe, testHookCfg), testHookCfg)
	assert.True(t, ourEntriesUpToDate(doc, testHookExe, testHookCfg), "同 exe 同配置 → 已最新")

	assert.False(t, ourEntriesUpToDate(doc, testHookExe2, testHookCfg), "exe 变了不是最新")
	assert.False(t, ourEntriesUpToDate(doc, testHookExe, `D:/other/agent.yaml`), "配置不同不是最新")

	// timeout 变了不是最新：改掉 Stop 条目的 timeout。
	var hooks map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(doc["hooks"], &hooks))
	var groups []json.RawMessage
	require.NoError(t, json.Unmarshal(hooks["Stop"], &groups))
	var group struct {
		Hooks []map[string]any `json:"hooks"`
	}
	require.NoError(t, json.Unmarshal(groups[0], &group))
	group.Hooks[0]["timeout"] = 999
	rawGroup, merr := json.Marshal(group)
	require.NoError(t, merr)
	groups[0] = rawGroup
	hooks["Stop"] = mustJSON(groups)
	doc["hooks"] = mustJSON(hooks)
	assert.False(t, ourEntriesUpToDate(doc, testHookExe, testHookCfg), "timeout 变了不是最新")
}

// TestPruneBackups_KeepsNewestTen 票 69：写完备份后只保留最近 10 份（文件
// 名含时间戳，按名字排序即按时间），更早的删掉。
func TestPruneBackups_KeepsNewestTen(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 13; i++ {
		name := fmt.Sprintf("claude-settings.202601%02d-120000.json", i)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600))
	}
	pruneBackups(dir, hooksBackupKeep)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, hooksBackupKeep, "只保留 10 份")
	// 留下的必须是字典序最新的 10 份（20260103 起的）。
	for i, ent := range entries {
		assert.Equal(t, fmt.Sprintf("claude-settings.202601%02d-120000.json", i+3), ent.Name())
	}
	// 目录不存在或 keep<=0 不出错。
	pruneBackups(filepath.Join(t.TempDir(), "missing"), hooksBackupKeep)
	pruneBackups(dir, 0)
}
