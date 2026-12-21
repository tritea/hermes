// hook 随远程助手启停（票 69 第二部分，spec 决策 81，修订决策 75 的"注入
// 一次一直留着"）：正常启动把本配置的四条 hook 条目按意愿加回（"已是最新
// 就不写、不备份"），正常退出撤掉本配置的条目；意愿记录按配置分键（v2，
// 兼容票 66 的旧形状）；每次真写设置文件前照旧备份（保留最近 10 份）。异
// 常退出来不及撤——条目留在设置文件里，由转发 hook 的运行锁探测兜住（不
// 上报、退 0）；下次启动加回命中"已是最新"不写。
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// hooksChoicePath 是意愿记录的路径（~/.hermes-agent/hooks_setup.json）。
// 变量而非函数：测试替换路径的缝（生产恒为缺省）。
var hooksChoicePath = DefaultHooksChoiceFile

// hooksChoice 是单个配置的意愿记录。
type hooksChoice struct {
	Choice string `json:"choice"` // "added" | "declined"
	// At 是记录时刻（RFC3339，只给排障）。
	At string `json:"at"`
}

// hooksChoiceFileV2 是 v2 意愿记录文件（按归一化配置路径分键）。
type hooksChoiceFileV2 struct {
	Version int                    `json:"version"`
	Configs map[string]hooksChoice `json:"configs"`
}

// validHooksChoiceWord 报告取值是否合法（"added" | "declined"）。
func validHooksChoiceWord(choice string) bool {
	return choice == "added" || choice == "declined"
}

// readHooksChoice 读取本配置的意愿：v2 文件按归一化配置路径查；票 66 的旧
// 形状（全局一份）按计划迁移——"added" 且设置文件里已有本配置的条目 → 当
// 作本配置已同意；"declined" → 当作本配置不同意；都不命中当没记录。没有
// 记录返回 false。
func readHooksChoice(cfgAbs string, getenv func(string) string) (hooksChoice, bool) {
	if getenv == nil {
		getenv = os.Getenv
	}
	raw, err := os.ReadFile(hooksChoicePath())
	if err != nil {
		return hooksChoice{}, false
	}
	var file struct {
		Version int                    `json:"version"`
		Configs map[string]hooksChoice `json:"configs"`
		Choice  string                 `json:"choice"`
		At      string                 `json:"at"`
	}
	if json.Unmarshal(raw, &file) != nil {
		return hooksChoice{}, false
	}
	if file.Configs != nil {
		if c, ok := file.Configs[normalizeConfigPath(cfgAbs)]; ok && validHooksChoiceWord(c.Choice) {
			return c, true
		}
		// v2 文件里本配置没有记录：不算问过（旧顶层字段在 v2 文件里忽略）。
		return hooksChoice{}, false
	}
	// 旧形状（票 66 全局一份）：按计划的迁移规则。
	if file.Choice == "declined" {
		return hooksChoice{Choice: "declined", At: file.At}, true
	}
	if file.Choice == "added" && settingsHasOurHooksFor(getenv, cfgAbs) {
		return hooksChoice{Choice: "added", At: file.At}, true
	}
	return hooksChoice{}, false
}

// writeHooksChoice 记录本配置的意愿（读-改-写，原子替换，0600/0700）：读
// 出现有文档保留未知键，换 v2 形状（version+configs 合并本配置）；旧顶层
// choice/at 键在迁移写时移除（信息已并进 configs）。
func writeHooksChoice(choice, cfgAbs string) error {
	doc := map[string]json.RawMessage{}
	if raw, err := os.ReadFile(hooksChoicePath()); err == nil {
		_ = json.Unmarshal(raw, &doc)
	}
	delete(doc, "choice")
	delete(doc, "at")
	var file hooksChoiceFileV2
	if raw, ok := doc["configs"]; ok {
		_ = json.Unmarshal(raw, &file.Configs)
	}
	if file.Configs == nil {
		file.Configs = map[string]hooksChoice{}
	}
	file.Version = 2
	file.Configs[normalizeConfigPath(cfgAbs)] = hooksChoice{
		Choice: choice,
		At:     time.Now().UTC().Format(time.RFC3339),
	}
	configsRaw, err := json.Marshal(file.Configs)
	if err != nil {
		return fmt.Errorf("failed to marshal hooks choice configs: %w", err)
	}
	doc["version"] = mustJSON(2)
	doc["configs"] = configsRaw
	raw, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("failed to marshal hooks choice file: %w", err)
	}
	return writePrivateFile(hooksChoicePath(), append(raw, '\n'))
}

// settingsHasOurHooksFor 报告设置文件里是否已有本配置的 Hermes 条目（票 66
// 时期的条目 + 第一次启动判定"问过没有"用；文件不存在或不是严格 JSON 视
// 为没有）。
func settingsHasOurHooksFor(getenv func(string) string, cfgAbs string) bool {
	raw, err := os.ReadFile(settingsPath(getenv))
	if err != nil {
		return false
	}
	doc, err := parseSettingsFile(raw)
	if err != nil {
		return false
	}
	hooks := parseHooksObject(doc["hooks"], true)
	for _, spec := range hookEvents {
		if len(ourEntryMapsInEvent(hooks, spec.Event, cfgAbs)) > 0 {
			return true
		}
	}
	return false
}

// hooksLifecycleInput 是启动加回 / 退出撤除的入参（测试注入）。
type hooksLifecycleInput struct {
	ConfigPath string
	// Config 是已加载的配置（loadHooksToken 用：加回前检查接入码在不在）。
	Config Config
	Exe    string // 缺省 currentExePath()
	Getenv func(string) string
}

// restoreHooksOnStart 是启动时的加回（票 69 §0.5 定案 3）：本配置的意愿是
// "added"（或票 66 时期留下的条目视为同意、补记）且接入码在，而条目不是
// 最新 → 加回并备份；已是最新不写、不备份；失败只写 stderr、照常启动。
// 返回是否真的写了设置文件。
func restoreHooksOnStart(in hooksLifecycleInput, stdout, stderr io.Writer) bool {
	if in.Getenv == nil {
		in.Getenv = os.Getenv
	}
	cfgAbs := absPath(in.ConfigPath)
	if strings.TrimSpace(cfgAbs) == "" {
		return false
	}
	exe := in.Exe
	if exe == "" {
		exe = currentExePath()
	}
	exe = absPath(exe)

	choice, ok := readHooksChoice(cfgAbs, in.Getenv)
	if !ok {
		// 票 66 时期手工 --hooks add 留下的条目没有记录：视为同意并补记，
		// 不再问。
		if settingsHasOurHooksFor(in.Getenv, cfgAbs) {
			if err := writeHooksChoice("added", cfgAbs); err != nil {
				fmt.Fprintf(stderr, "记录选择失败：%v\n", err)
			}
			choice = hooksChoice{Choice: "added"}
		} else {
			return false
		}
	}
	if choice.Choice != "added" {
		return false
	}
	if token, _ := loadHooksToken(in.Config); token == "" {
		fmt.Fprintln(stderr, "提示：未配置 hooks 接入码，跳过把 hook 加回 Claude Code（转发不会生效）。")
		return false
	}

	settingsFile := settingsPath(in.Getenv)
	backupDir := DefaultHooksBackupDir()
	if raw, err := os.ReadFile(settingsFile); err == nil {
		if doc, perr := parseSettingsFile(raw); perr == nil {
			if serr := validateSettingsShape(doc); serr == nil && ourEntriesUpToDate(doc, exe, cfgAbs) {
				return false // 已是最新：不写、不备份
			}
		}
	}

	plan, err := planSettingsChange(settingsFile, "add", exe, cfgAbs, backupDir)
	if err != nil {
		if isSettingsManualFallback(err) {
			printManualHooksConfig(stdout, exe, cfgAbs)
			fmt.Fprintf(stderr, "设置文件不是严格 JSON 或结构不支持（%s）：未自动加回，请手工合并上面的配置。\n", settingsFile)
			return false
		}
		fmt.Fprintf(stderr, "加回 hook 失败：%v\n", err)
		return false
	}
	if err := applySettingsPlan(plan, backupDir); err != nil {
		fmt.Fprintf(stderr, "加回 hook 失败：%v\n", err)
		return false
	}
	if plan.OldExists {
		fmt.Fprintf(stdout, "已把 Hermes 的 hook 加回 %s（备份：%s）\n", plan.Path, plan.BackupPath)
	} else {
		fmt.Fprintf(stdout, "已把 Hermes 的 hook 加回 %s\n", plan.Path)
	}
	return true
}

// removeHooksOnExit 是正常退出时的撤除（票 69 §0.5 定案 4）：只删本配置的
// 条目；没有可删的不动文件；失败只写一行 stderr、退出码不变。返回是否真
// 的删了（有可删条目且写入成功）。
func removeHooksOnExit(in hooksLifecycleInput, stderr io.Writer) bool {
	if in.Getenv == nil {
		in.Getenv = os.Getenv
	}
	cfgAbs := absPath(in.ConfigPath)
	if strings.TrimSpace(cfgAbs) == "" {
		return false
	}
	exe := in.Exe
	if exe == "" {
		exe = currentExePath()
	}
	exe = absPath(exe)

	settingsFile := settingsPath(in.Getenv)
	backupDir := DefaultHooksBackupDir()
	plan, err := planSettingsChange(settingsFile, "remove", exe, cfgAbs, backupDir)
	if err != nil {
		if isSettingsManualFallback(err) {
			fmt.Fprintf(stderr, "设置文件不是严格 JSON 或结构不支持（%s）：未自动撤除，条目由转发 hook 的运行锁探测兜住。\n", settingsFile)
			return false
		}
		fmt.Fprintf(stderr, "撤除 hook 失败：%v\n", err)
		return false
	}
	if len(plan.Removed) == 0 {
		return false
	}
	if err := applySettingsPlan(plan, backupDir); err != nil {
		fmt.Fprintf(stderr, "撤除 hook 失败：%v\n", err)
		return false
	}
	fmt.Fprintf(stderr, "已撤除 Hermes 的 hook 条目（%d 条，本配置），条目随下次启动加回。\n", len(plan.Removed))
	return true
}
