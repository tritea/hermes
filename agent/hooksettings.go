// Claude Code 设置文件的合并与移除（票 66，spec 决策 75 方案 C）：只增删
// Hermes 自己的命令型 hook 条目（命令的文件名是 hermes-agent(.exe) 且 args
// 含 "hook"），其余键原样保留。写前备份旧件到 ~/.hermes-agent/backups/
// （0600，目录 0700），同目录临时文件 + rename 原子写；不是严格 JSON 的
// 设置文件不硬改（判定就是严格解析失败），由调用方打印手工粘贴的配置。
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// errSettingsNotStrictJSON 标记设置文件不是严格 JSON（带注释、尾逗号等）：
// 调用方据此走“打印配置让用户手工粘贴”的退路（退出码 2）。
var errSettingsNotStrictJSON = errors.New("设置文件不是严格 JSON")

// errHookPathHasQuote 标记要写进设置文件的路径含双引号（票 66 E2E 修复）：
// 单条命令字符串的形态无法安全引用，拒绝写入并说明原因。
var errHookPathHasQuote = errors.New("路径包含双引号")

// errSettingsUnsupportedShape 标记设置文件虽是严格 JSON，但 hooks 不是对象
// 或某个事件的值不是数组（票 66 审查项 7a）：同样不修改文件，走手工粘贴退路。
var errSettingsUnsupportedShape = errors.New("设置文件结构不支持")

// isSettingsManualFallback 报告设置文件是否应走“不修改、打印配置让用户手工
// 粘贴、退出码 2”的退路。
func isSettingsManualFallback(err error) bool {
	return errors.Is(err, errSettingsNotStrictJSON) || errors.Is(err, errSettingsUnsupportedShape)
}

const (
	hooksSettingsFile     = "settings.json"
	hooksBackupPrefix     = "claude-settings."
	hooksBackupTimeLayout = "20060102-150405"
	hooksBackupSuffix     = ".json"
)

// HookChange 是一条被加或被删的 hook 条目（确认步骤逐行打印用）。
type HookChange struct {
	Event string          // Claude Code 事件名（如 Stop）
	Entry json.RawMessage // hook 对象本身的紧凑 JSON
}

// SettingsPlan 是一次设置文件改动的计划（读 → 算增删清单 → 算备份路径）。
type SettingsPlan struct {
	Path       string
	Action     string // "add" | "remove"
	OldExists  bool
	OldRaw     []byte
	NewRaw     []byte
	BackupPath string
	Added      []HookChange
	Removed    []HookChange
}

// settingsPath 返回用户级设置文件路径：CLAUDE_CONFIG_DIR 非空时用它下面的
// settings.json，否则 ~/.claude/settings.json（Windows 上 ~ 是 %USERPROFILE%）。
func settingsPath(getenv func(string) string) string {
	if getenv != nil {
		if dir := strings.TrimSpace(getenv("CLAUDE_CONFIG_DIR")); dir != "" {
			return filepath.Join(dir, hooksSettingsFile)
		}
	}
	home, err := os.UserHomeDir()
	if (err != nil || home == "") && getenv != nil {
		if h := strings.TrimSpace(getenv("HOME")); h != "" {
			home = h
		}
	}
	return filepath.Join(home, ".claude", hooksSettingsFile)
}

// parseSettingsFile 严格解析设置文件（编码/json 的严格 JSON：注释、尾逗号
// 都是语法错误）。空文件按空对象处理；根必须是 JSON 对象且无尾随内容。
func parseSettingsFile(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")))
	if len(trimmed) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("%w：根不是 JSON 对象", errSettingsNotStrictJSON)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var doc map[string]json.RawMessage
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w：%v", errSettingsNotStrictJSON, err)
	}
	if doc == nil {
		return nil, fmt.Errorf("%w：根不是 JSON 对象", errSettingsNotStrictJSON)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w：JSON 之后有多余内容", errSettingsNotStrictJSON)
	}
	return doc, nil
}

// encodeSettings 把文档按规范格式重排（两空格缩进、键按字母序、末尾换行），
// 关闭 HTML 转义（< > & 保持原样，不变成 \u003c 之类）。
func encodeSettings(doc map[string]json.RawMessage) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil
	}
	return buf.Bytes()
}

// hookCommandParts 是从单条命令字符串里解析出的三段（识别自己的条目用）。
type hookCommandParts struct {
	Exe    string
	Config string
	Event  string
}

// isHermesExePath 报告路径的文件名是不是 hermes-agent.exe 或 hermes-agent
// （Windows 大小写不敏感；兼容正反斜杠分隔）。
func isHermesExePath(p string) bool {
	if p == "" {
		return false
	}
	base := p
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	if base == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(base, "hermes-agent.exe") || strings.EqualFold(base, "hermes-agent")
	}
	return base == "hermes-agent.exe" || base == "hermes-agent"
}

// parseHookCommand 解析单条命令字符串形态（票 66 E2E 修复后的条目）：
//
//	"<exe>" --config "<cfg>" hook <event>
//
// 去掉首尾空白后必须整条恰好符合这个形态（不允许多余参数/命令），事件必须
// 是四个核心事件之一，可执行文件名必须是 hermes-agent(.exe)。
func parseHookCommand(command string) (hookCommandParts, bool) {
	s := strings.TrimSpace(command)
	if len(s) < 2 || s[0] != '"' {
		return hookCommandParts{}, false
	}
	i := strings.IndexByte(s[1:], '"')
	if i <= 0 {
		return hookCommandParts{}, false
	}
	exe := s[1 : 1+i]
	if !isHermesExePath(exe) {
		return hookCommandParts{}, false
	}
	rest := s[1+i+1:]
	const configPrefix = ` --config "`
	if !strings.HasPrefix(rest, configPrefix) {
		return hookCommandParts{}, false
	}
	rest = rest[len(configPrefix):]
	j := strings.IndexByte(rest, '"')
	if j <= 0 {
		return hookCommandParts{}, false
	}
	cfgPath := rest[:j]
	rest = rest[j+1:]
	const hookPrefix = " hook "
	if !strings.HasPrefix(rest, hookPrefix) {
		return hookCommandParts{}, false
	}
	eventKey := rest[len(hookPrefix):]
	if _, ok := hookEventByKey(eventKey); !ok {
		return hookCommandParts{}, false
	}
	return hookCommandParts{Exe: exe, Config: cfgPath, Event: eventKey}, true
}

// isOurHookEntry 按 §0 第 5 条的规则（票 66 E2E 修复后调整）判定一条 hook
// 条目是不是 Hermes 的：type=="command"，且 command 去掉首尾空白后是引号包
// 住的可执行文件路径（文件名 hermes-agent.exe 或 hermes-agent）+ ` --config `
// + 引号包住的配置路径 + ` hook ` + 四个事件名之一。
func isOurHookEntry(entry map[string]json.RawMessage) bool {
	var typ string
	if raw, ok := entry["type"]; !ok || json.Unmarshal(raw, &typ) != nil || typ != "command" {
		return false
	}
	var cmd string
	if raw, ok := entry["command"]; !ok || json.Unmarshal(raw, &cmd) != nil {
		return false
	}
	_, ok := parseHookCommand(cmd)
	return ok
}

// validateHookEntryPaths 校验能安全生成单条命令字符串（双引号路径无法引用）；
// 写入条目之前调用，拒绝写入并说明原因。
func validateHookEntryPaths(exe, cfgPath string) error {
	if exe == "" || cfgPath == "" {
		return errors.New("可执行文件或配置文件路径为空")
	}
	if strings.Contains(exe, `"`) || strings.Contains(cfgPath, `"`) {
		return fmt.Errorf("%w：可执行文件路径或配置文件路径不能含双引号", errHookPathHasQuote)
	}
	return nil
}

// hookCommandString 生成写进设置文件的单条命令字符串：路径反斜杠换成
// 正斜杠，两段路径各自用双引号包住。
func hookCommandString(exe, cfgPath, eventKey string) (string, error) {
	if err := validateHookEntryPaths(exe, cfgPath); err != nil {
		return "", err
	}
	exeSlash := strings.ReplaceAll(exe, `\`, `/`)
	cfgSlash := strings.ReplaceAll(cfgPath, `\`, `/`)
	return `"` + exeSlash + `" --config "` + cfgSlash + `" hook ` + eventKey, nil
}

// hookCommandEntry 是写进设置文件的命令型 hook 条目（票 66 E2E 修复后的
// 单条命令字符串形态：不再写 args 字段）。
type hookCommandEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
}

// ourHookEntry 构造一个事件的 hook 对象本身（紧凑 JSON）；路径含双引号时
// 返回 errHookPathHasQuote。
func ourHookEntry(spec hookEventSpec, exe, cfg string) (json.RawMessage, error) {
	command, err := hookCommandString(exe, cfg, spec.Key)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(hookCommandEntry{
		Type:    "command",
		Command: command,
		Timeout: spec.EntryTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal hook entry: %w", err)
	}
	return raw, nil
}

// ourHookMatcher 把 hook 对象包成匹配组 {"hooks":[...]}（不写 matcher）。
func ourHookMatcher(entry json.RawMessage) json.RawMessage {
	raw, err := json.Marshal(struct {
		Hooks []json.RawMessage `json:"hooks"`
	}{Hooks: []json.RawMessage{entry}})
	if err != nil {
		return nil
	}
	return raw
}

// ourHookEntries 构造四个核心事件的设置条目：事件名 → 匹配组 RawMessage。
func ourHookEntries(exe, cfg string) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(hookEvents))
	for _, spec := range hookEvents {
		entry, err := ourHookEntry(spec, exe, cfg)
		if err != nil {
			return nil, err
		}
		out[spec.Event] = ourHookMatcher(entry)
	}
	return out, nil
}

// cloneRawMap 浅拷贝顶层 map（RawMessage 字节不可变，共享安全）。
func cloneRawMap(doc map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(doc))
	for k, v := range doc {
		out[k] = v
	}
	return out
}

// mustJSON 把值编成紧凑 JSON（结构由调用方保证可序列化）。
func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return raw
}

// compactRaw 返回 raw 的紧凑副本（不改原切片）。
func compactRaw(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return append(json.RawMessage(nil), raw...)
	}
	return append(json.RawMessage(nil), buf.Bytes()...)
}

// ourHookEntryConfig 取一条 Hermes 条目里的 --config 路径（票 69：条目按
// 配置区分的基础）。不是 Hermes 条目时返回 false。
func ourHookEntryConfig(entry map[string]json.RawMessage) (string, bool) {
	var cmd string
	if raw, ok := entry["command"]; !ok || json.Unmarshal(raw, &cmd) != nil {
		return "", false
	}
	parts, ok := parseHookCommand(cmd)
	if !ok {
		return "", false
	}
	return parts.Config, true
}

// filterHookGroups 从事件数组的匹配组里删掉配置等于 cfgAbs 的 Hermes 条目
// （票 69：条目按配置区分——别的配置的 Hermes 条目与用户自己的条目一律不
// 动）：返回保留的组与被删的条目。被删空的匹配组整组丢掉，不留空壳。
func filterHookGroups(groups []json.RawMessage, cfgAbs string) (kept []json.RawMessage, removed []json.RawMessage) {
	for _, g := range groups {
		var gm map[string]json.RawMessage
		if err := json.Unmarshal(g, &gm); err != nil || gm == nil {
			kept = append(kept, g)
			continue
		}
		rawHooks, hasHooks := gm["hooks"]
		if !hasHooks {
			kept = append(kept, g)
			continue
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(rawHooks, &entries); err != nil {
			kept = append(kept, g)
			continue
		}
		var keptEntries []json.RawMessage
		removedAny := false
		for _, e := range entries {
			var em map[string]json.RawMessage
			ours := json.Unmarshal(e, &em) == nil && em != nil && isOurHookEntry(em)
			if ours && samePath(mustConfigOf(em), cfgAbs) {
				removed = append(removed, compactRaw(e))
				removedAny = true
				continue
			}
			keptEntries = append(keptEntries, e)
		}
		if removedAny && len(keptEntries) == 0 {
			continue // 组被删空
		}
		if !removedAny {
			kept = append(kept, g)
			continue
		}
		gm["hooks"] = mustJSON(keptEntries)
		kept = append(kept, mustJSON(gm))
	}
	return kept, removed
}

// mustConfigOf 取 Hermes 条目的配置路径（调用方已保证是自己的条目；解不出
// 返回空串，按不匹配处理）。
func mustConfigOf(entry map[string]json.RawMessage) string {
	cfg, _ := ourHookEntryConfig(entry)
	return cfg
}

// parseHooksObject 把顶层 hooks 值解析成事件对象（缺失或不是对象时按空对
// 象处理）。
func parseHooksObject(raw json.RawMessage, exists bool) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	if !exists {
		return out
	}
	var hooks map[string]json.RawMessage
	if err := json.Unmarshal(raw, &hooks); err != nil || hooks == nil {
		return out
	}
	return hooks
}

// mergeOurHooks 是纯函数：每个事件里先删掉配置等于 cfgAbs 的旧自身条目，
// 再追加新条目（upsert：可执行文件挪了位置重跑 add 即修正）；别的配置的
// Hermes 条目与用户条目一律不动，其余键不动。
func mergeOurHooks(doc, ours map[string]json.RawMessage, cfgAbs string) map[string]json.RawMessage {
	out := cloneRawMap(doc)
	hooksRaw, hasHooks := out["hooks"]
	hooks := parseHooksObject(hooksRaw, hasHooks)
	for event, matcher := range ours {
		var groups []json.RawMessage
		if raw, ok := hooks[event]; ok {
			_ = json.Unmarshal(raw, &groups)
		}
		kept, _ := filterHookGroups(groups, cfgAbs)
		kept = append(kept, matcher)
		hooks[event] = mustJSON(kept)
	}
	out["hooks"] = mustJSON(hooks)
	return out
}

// removeOurHooks 是纯函数：只删配置等于 cfgAbs 的 Hermes 条目；别的配置的
// Hermes 条目与用户条目不动；删空的匹配组、事件数组、hooks 对象顺手删掉，
// 其余键一律不动。
func removeOurHooks(doc map[string]json.RawMessage, cfgAbs string) map[string]json.RawMessage {
	out := cloneRawMap(doc)
	hooksRaw, hasHooks := out["hooks"]
	if !hasHooks {
		return out
	}
	var hooks map[string]json.RawMessage
	if err := json.Unmarshal(hooksRaw, &hooks); err != nil || hooks == nil {
		return out // hooks 不是对象：不动
	}
	for event, raw := range hooks {
		var groups []json.RawMessage
		if err := json.Unmarshal(raw, &groups); err != nil {
			continue // 非数组结构不动
		}
		kept, _ := filterHookGroups(groups, cfgAbs)
		if len(kept) == 0 {
			delete(hooks, event)
			continue
		}
		hooks[event] = mustJSON(kept)
	}
	if len(hooks) == 0 {
		delete(out, "hooks")
	} else {
		out["hooks"] = mustJSON(hooks)
	}
	return out
}

// collectOurEntries 列出文档里配置等于 cfgAbs 的 Hermes 条目（用于确认步
// 骤的移除清单与状态统计；别的配置的条目不算）。
func collectOurEntries(doc map[string]json.RawMessage, cfgAbs string) []HookChange {
	hooksRaw, ok := doc["hooks"]
	if !ok {
		return nil
	}
	hooks := parseHooksObject(hooksRaw, true)
	events := make([]string, 0, len(hooks))
	for event := range hooks {
		events = append(events, event)
	}
	sort.Strings(events)
	var out []HookChange
	for _, event := range events {
		for _, em := range ourEntryMapsInEvent(hooks, event, cfgAbs) {
			out = append(out, HookChange{Event: event, Entry: compactRaw(mustJSON(em))})
		}
	}
	return out
}

// nextBackupPath 取 ~/.hermes-agent/backups/claude-settings.<YYYYMMDD-HHMMSS>.json；
// 同一秒已被占用时时间戳顺延一秒，不覆盖已有备份。
func nextBackupPath(dir string, now time.Time) string {
	for {
		name := hooksBackupPrefix + now.Format(hooksBackupTimeLayout) + hooksBackupSuffix
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err != nil {
			return p
		}
		now = now.Add(time.Second)
	}
}

// validateSettingsShape 校验 hooks 段的形状（票 66 审查项 7a）：hooks 必须
// 是对象，其中每个事件的值必须是数组。形状不支持时由调用方走手工粘贴退路，
// 合并/移除不能覆盖用户原有内容。
func validateSettingsShape(doc map[string]json.RawMessage) error {
	rawHooks, ok := doc["hooks"]
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(rawHooks)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%w：hooks 不是对象", errSettingsUnsupportedShape)
	}
	var hooks map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &hooks); err != nil || hooks == nil {
		return fmt.Errorf("%w：hooks 不是对象", errSettingsUnsupportedShape)
	}
	for event, rawEvent := range hooks {
		ev := bytes.TrimSpace(rawEvent)
		if len(ev) == 0 || ev[0] != '[' {
			return fmt.Errorf("%w：hooks.%s 不是数组", errSettingsUnsupportedShape, event)
		}
		var groups []json.RawMessage
		if err := json.Unmarshal(ev, &groups); err != nil {
			return fmt.Errorf("%w：hooks.%s 不是数组", errSettingsUnsupportedShape, event)
		}
	}
	return nil
}

// planSettingsChange 读设置文件、算增删清单与新内容、算备份路径（不写文件）。
// 不是严格 JSON 或结构不支持时返回对应哨兵错误（调用方走手工粘贴退路）。
func planSettingsChange(path, action, exe, cfg, backupDir string) (SettingsPlan, error) {
	if action != "add" && action != "remove" {
		return SettingsPlan{}, fmt.Errorf("unknown hooks action %q", action)
	}
	plan := SettingsPlan{
		Path:       path,
		Action:     action,
		BackupPath: nextBackupPath(backupDir, time.Now()),
	}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		plan.OldExists = true
		plan.OldRaw = raw
	case os.IsNotExist(err):
		// 新建：空文档
	default:
		return SettingsPlan{}, fmt.Errorf("failed to read settings file %s: %w", path, err)
	}
	doc := map[string]json.RawMessage{}
	if plan.OldExists {
		parsed, err := parseSettingsFile(raw)
		if err != nil {
			return SettingsPlan{}, err
		}
		if err := validateSettingsShape(parsed); err != nil {
			return SettingsPlan{}, err
		}
		doc = parsed
	}
	plan.Removed = collectOurEntries(doc, cfg)
	if action == "add" {
		ours, err := ourHookEntries(exe, cfg)
		if err != nil {
			return SettingsPlan{}, err
		}
		for _, spec := range hookEvents {
			entry, err := ourHookEntry(spec, exe, cfg)
			if err != nil {
				return SettingsPlan{}, err
			}
			plan.Added = append(plan.Added, HookChange{Event: spec.Event, Entry: entry})
		}
		doc = mergeOurHooks(doc, ours, cfg)
	} else {
		doc = removeOurHooks(doc, cfg)
	}
	plan.NewRaw = encodeSettings(doc)
	if plan.NewRaw == nil {
		return SettingsPlan{}, errors.New("failed to encode settings document")
	}
	return plan, nil
}

// ourEntriesUpToDate 报告文档里四个核心事件的条目是否与当前要写的一字不差
// （命令串与 timeout 都相同，票 69 §0.5）：启动加回用它实现"已是最新就不
// 写、不备份"。条目缺失、exe 变了、timeout 变了都算不是最新。
func ourEntriesUpToDate(doc map[string]json.RawMessage, exe, cfgAbs string) bool {
	hooksRaw, ok := doc["hooks"]
	if !ok {
		return false
	}
	hooks := parseHooksObject(hooksRaw, true)
	for _, spec := range hookEvents {
		entry, err := ourHookEntry(spec, exe, cfgAbs)
		if err != nil {
			return false
		}
		var want hookCommandEntry
		if json.Unmarshal(entry, &want) != nil {
			return false
		}
		entries := ourEntryMapsInEvent(hooks, spec.Event, cfgAbs)
		if len(entries) != 1 {
			return false
		}
		var got hookCommandEntry
		if json.Unmarshal(mustJSON(entries[0]), &got) != nil {
			return false
		}
		if got.Command != want.Command || got.Timeout != want.Timeout {
			return false
		}
	}
	return true
}

// hooksBackupKeep 是设置文件备份的保留份数（票 69 §1 定案 9）：每次真写前
// 都备份，保留最近 10 份，更早的删掉。
const hooksBackupKeep = 10

// pruneBackups 只保留 dir 里最近 keep 份备份（文件名含时间戳，按名字排序即
// 按时间；多余删旧，尽力而为——删除失败静默跳过）。
func pruneBackups(dir string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, hooksBackupPrefix) || !strings.HasSuffix(name, hooksBackupSuffix) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for i := 0; i < len(names)-keep; i++ {
		_ = os.Remove(filepath.Join(dir, names[i]))
	}
}

// applySettingsPlan 执行计划：旧文件存在时先备份（0600，目录 0700），再在
// 设置文件同目录写临时文件并 rename（原子替换）；票 69：备份后顺手把更早
// 的多余备份清到最近 10 份。
func applySettingsPlan(plan SettingsPlan, backupDir string) error {
	if plan.Path == "" {
		return errors.New("settings plan has no path")
	}
	if len(plan.NewRaw) == 0 {
		return errors.New("settings plan has no content")
	}
	if plan.OldExists {
		backupPath := plan.BackupPath
		if backupPath == "" {
			backupPath = nextBackupPath(backupDir, time.Now())
		} else if _, err := os.Stat(backupPath); err == nil {
			backupPath = nextBackupPath(filepath.Dir(backupPath), time.Now())
		}
		if dir := filepath.Dir(backupPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return fmt.Errorf("failed to create backup dir %s: %w", dir, err)
			}
		}
		if err := os.WriteFile(backupPath, plan.OldRaw, 0o600); err != nil {
			return fmt.Errorf("failed to write settings backup %s: %w", backupPath, err)
		}
		pruneBackups(filepath.Dir(backupPath), hooksBackupKeep)
	}

	dir := filepath.Dir(plan.Path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("failed to create settings dir %s: %w", dir, err)
		}
	}
	perm := os.FileMode(0o600)
	if info, err := os.Stat(plan.Path); err == nil {
		perm = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create settings temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(plan.NewRaw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write settings temp file %s: %w", tmpName, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to set settings file mode: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close settings temp file %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, plan.Path); err != nil {
		return fmt.Errorf("failed to replace settings file %s: %w", plan.Path, err)
	}
	cleanup = false
	return nil
}
