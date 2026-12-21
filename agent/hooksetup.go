// --hooks add|remove|status 与第一次启动询问（票 66，spec 决策 75 方案 B/C/D）：
// 本机开关，不需要代理 Token、不连服务器。接入码只上报（hooks 用途），
// 不打印、不进日志、不进 Claude Code 的设置文件；交互粘贴时写进
// ~/.hermes-agent/hooks_token（0600）。第一次启动问一次并记在
// ~/.hermes-agent/hooks_setup.json。
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// hooksTokenPath 返回 hooks 用途接入码文件路径：agent.yaml 的
// hooks.token_file 优先，缺省 ~/.hermes-agent/hooks_token。
func hooksTokenPath(cfg Config) string {
	if p := strings.TrimSpace(cfg.Hooks.TokenFile); p != "" {
		return p
	}
	return DefaultHooksTokenFile()
}

// loadHooksToken 按序取 hooks 用途的接入码：agent.yaml 的 hooks.token →
// 文件 hooks.token_file（缺省 ~/.hermes-agent/hooks_token）。来源是
// "agent.yaml" 或 "file"；都没有返回空串。
func loadHooksToken(cfg Config) (token, source string) {
	if tok := strings.TrimSpace(cfg.Hooks.Token); tok != "" {
		return tok, "agent.yaml"
	}
	raw, err := os.ReadFile(hooksTokenPath(cfg))
	if err != nil {
		return "", ""
	}
	if tok := strings.TrimSpace(string(raw)); tok != "" {
		return tok, "file"
	}
	return "", ""
}

// saveHooksTokenFile 把交互粘贴的接入码写进文件（一行、0600、原子替换）。
func saveHooksTokenFile(path, token string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("hooks token file path is empty")
	}
	return writePrivateFile(path, []byte(strings.TrimSpace(token)+"\n"))
}

// writePrivateFile 先写同目录临时文件再 rename（0600，父目录 0700）。
func writePrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("failed to create dir %s: %w", dir, err)
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("failed to write temp file %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("failed to replace %s: %w", path, err)
	}
	return nil
}

// stdinIsTerminal 报告标准输入是不是交互终端（字符设备；不引入 x/term）。
func stdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// hooksSwitchInput 是 --hooks 开关的入参（测试注入）。
type hooksSwitchInput struct {
	Action      string // "add" | "remove" | "status"
	ConfigPath  string
	Folders     []string // --folder 覆盖（空 = 用配置里的）
	Yes         bool     // 非交互确认写入
	Getenv      func(string) string
	Exe         string // 当前可执行文件路径（缺省 os.Executable()）
	Interactive bool   // stdin 是终端
}

// hooksSetupInput 是第一次启动询问的入参。
type hooksSetupInput struct {
	ConfigPath  string
	Config      Config
	Exe         string
	Getenv      func(string) string
	Interactive bool
	// PromptTimeout 是第一次询问等回答的时限（0 = 缺省 30 秒；测试注入用）。
	PromptTimeout time.Duration
}

// hooksSetupPromptTimeout 是第一次启动询问等回答的缺省时限（票 66 审查项
// 2）：计划任务/隐藏控制台起的代理没人回答，不能让启动无限卡在提问上。
const hooksSetupPromptTimeout = 30 * time.Second

// printHooksAddHint 打印“可运行 --hooks add”的一句提示（非交互与提问超时）。
func printHooksAddHint(w io.Writer) {
	fmt.Fprintln(w, "提示：可运行 hermes-agent --hooks add 把 Hermes 的 hook 加进这台电脑的 Claude Code（只对允许的文件夹生效）。")
}

// currentExePath 返回当前可执行文件的绝对路径（写入设置文件的 command）。
func currentExePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return absPath(exe)
}

// absPath 把路径解析成绝对路径（失败时原样返回）。
func absPath(p string) string {
	if p == "" {
		return p
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// readLine 从同一个 bufio.Reader 读一行（token 提示与确认共用，避免缓冲丢字节）。
func readLine(r *bufio.Reader) (string, error) {
	return r.ReadString('\n')
}

// printManualHooksConfig 在设置文件不是严格 JSON 时打印四条配置，供用户
// 手工合并（不含接入码）。
func printManualHooksConfig(w io.Writer, exe, cfg string) {
	fmt.Fprintln(w, "设置文件不是严格 JSON：未修改。请手工把下面四条合并进 hooks 字段：")
	for _, spec := range hookEvents {
		entry, err := ourHookEntry(spec, exe, cfg)
		if err != nil {
			fmt.Fprintf(w, "  无法生成 %s 的条目：%v\n", spec.Event, err)
			continue
		}
		fmt.Fprintf(w, "  %q: [%s]\n", spec.Event, string(ourHookMatcher(entry)))
	}
}

// runHooksSwitch 处理 `hermes-agent --hooks add|remove|status`：返回退出码
// （0 成功或取消；2 非交互缺 --yes/接入码缺失/缺 --config/设置文件不是严格
// JSON；1 读写文件失败）。不需要代理 Token、不连服务器。
func runHooksSwitch(in hooksSwitchInput, stdin io.Reader, stdout, stderr io.Writer) int {
	if in.Getenv == nil {
		in.Getenv = os.Getenv
	}
	switch in.Action {
	case "add", "remove", "status":
	default:
		fmt.Fprintf(stderr, "未知的 --hooks 值 %q（可用：add | remove | status）\n", in.Action)
		return 2
	}
	if strings.TrimSpace(in.ConfigPath) == "" {
		fmt.Fprintln(stderr, "--hooks 需要 --config <agent.yaml>")
		return 2
	}
	cfg, err := loadRelayConfig(in.ConfigPath)
	if err != nil {
		fmt.Fprintf(stderr, "配置错误：%v\n", err)
		return 2
	}
	if len(in.Folders) > 0 {
		cfg.Folders = in.Folders
	}
	exe := in.Exe
	if exe == "" {
		exe = currentExePath()
	}
	exe = absPath(exe)
	cfgAbs := absPath(in.ConfigPath)

	switch in.Action {
	case "status":
		return runHooksStatus(in, cfg, exe, stdout, stderr)
	case "add":
		code, _ := executeHooksAdd(in, cfg, exe, cfgAbs, bufio.NewReader(stdin), stdout, stderr)
		return code
	default:
		return executeHooksRemove(in, cfg, exe, cfgAbs, bufio.NewReader(stdin), stdout, stderr)
	}
}

// printHooksPlan 打印确认步骤的内容：目标文件、备份位置、要加/删的条目
// （每条一行紧凑 JSON）与“其余键原样保留（重新排版）”。
func printHooksPlan(plan SettingsPlan, stdout io.Writer) {
	fmt.Fprintf(stdout, "设置文件：%s\n", plan.Path)
	if plan.OldExists {
		fmt.Fprintf(stdout, "备份位置：%s\n", plan.BackupPath)
	} else {
		fmt.Fprintln(stdout, "备份位置：（文件尚不存在，无需备份）")
	}
	changes := plan.Added
	verb := "要加入的条目"
	if plan.Action == "remove" {
		changes = plan.Removed
		verb = "要删除的条目"
	}
	fmt.Fprintf(stdout, "%s：\n", verb)
	for _, ch := range changes {
		fmt.Fprintf(stdout, "  %s: %s\n", ch.Event, string(ch.Entry))
	}
	fmt.Fprintln(stdout, "其余键原样保留（文件会按规范格式重新排版，原件在备份里）。")
}

// confirmHooksPlan 处理确认与写入：交互终端等一行 y/yes（其它与 EOF 取消，
// 退出 0、不动文件）；非交互没有 --yes 打印同样的内容并退出 2，有 --yes 直
// 接写。返回退出码与是否真的写入了设置文件。
func confirmHooksPlan(in hooksSwitchInput, plan SettingsPlan, reader *bufio.Reader, backupDir string, stdout, stderr io.Writer) (int, bool) {
	if in.Interactive {
		printHooksPlan(plan, stdout)
		fmt.Fprint(stdout, "确认写入？[y/N] ")
		line, _ := readLine(reader)
		ans := strings.ToLower(strings.TrimSpace(line))
		if ans != "y" && ans != "yes" {
			fmt.Fprintln(stdout, "已取消，未修改设置文件。")
			return 0, false
		}
	} else if !in.Yes {
		printHooksPlan(plan, stdout)
		fmt.Fprintln(stderr, "非交互模式：加 --yes 确认写入（未修改设置文件）。")
		return 2, false
	}
	if err := applySettingsPlan(plan, backupDir); err != nil {
		fmt.Fprintf(stderr, "写入设置文件失败：%v\n", err)
		return 1, false
	}
	if plan.OldExists {
		fmt.Fprintf(stdout, "已写入 %s（备份：%s）\n", plan.Path, plan.BackupPath)
	} else {
		fmt.Fprintf(stdout, "已写入 %s\n", plan.Path)
	}
	return 0, true
}

// executeHooksAdd 执行 add：接入码缺失时交互粘贴（先留在内存），算出计划、
// 用户确认通过并写完设置文件后才保存 hooks_token——取消的任何路径（回答
// N、直接回车、断开输入、设置文件不是严格 JSON/结构不支持）都不写文件。
// 第二个返回值报告是否真的写入了设置文件。
func executeHooksAdd(in hooksSwitchInput, cfg Config, exe, cfgAbs string, reader *bufio.Reader, stdout, stderr io.Writer) (int, bool) {
	if err := validateHookEntryPaths(exe, cfgAbs); err != nil {
		fmt.Fprintf(stderr, "无法生成 hook 条目：%v\n", err)
		return 2, false
	}
	pastedToken := ""
	if token, _ := loadHooksToken(cfg); token == "" {
		if !in.Interactive {
			fmt.Fprintln(stderr, "未配置 hooks 接入码：请在网页创建一个 hooks 用途的接入码，写进 agent.yaml 的 hooks.token（或交互运行 --hooks add 粘贴）。")
			return 2, false
		}
		fmt.Fprint(stdout, "请粘贴 hooks 用途的接入码（网页创建，hermes_ 开头，回车确认）：")
		line, err := readLine(reader)
		if err != nil && line == "" {
			fmt.Fprintln(stderr, "未收到接入码，已取消。")
			return 2, false
		}
		tok := strings.TrimSpace(line)
		if !strings.HasPrefix(tok, "hermes_") {
			fmt.Fprintln(stderr, "接入码格式不对：应以 hermes_ 开头；未写入任何内容。")
			return 2, false
		}
		pastedToken = tok
	}
	path := settingsPath(in.Getenv)
	backupDir := DefaultHooksBackupDir()
	plan, err := planSettingsChange(path, "add", exe, cfgAbs, backupDir)
	if err != nil {
		if isSettingsManualFallback(err) {
			printManualHooksConfig(stdout, exe, cfgAbs)
			fmt.Fprintf(stderr, "设置文件不是严格 JSON 或结构不支持（%s）：未修改，请手工合并上面的配置。\n", path)
			return 2, false
		}
		if errors.Is(err, errHookPathHasQuote) {
			fmt.Fprintf(stderr, "无法生成 hook 条目：%v\n", err)
			return 2, false
		}
		fmt.Fprintf(stderr, "读取设置文件失败：%v\n", err)
		return 1, false
	}
	code, written := confirmHooksPlan(in, plan, reader, backupDir, stdout, stderr)
	if written && pastedToken != "" {
		if err := saveHooksTokenFile(hooksTokenPath(cfg), pastedToken); err != nil {
			fmt.Fprintf(stderr, "保存接入码失败：%v\n", err)
			return 1, true
		}
	}
	if written {
		// 票 69：真的写进了设置文件才记"同意"（取消的任何路径都不记）。
		if err := writeHooksChoice("added", cfgAbs); err != nil {
			fmt.Fprintf(stderr, "记录选择失败：%v\n", err)
		}
	}
	return code, written
}

// executeHooksRemove 执行 remove：只删本配置的条目；没有可删的不动文件；
// 真删了（用户确认写入）记"不同意"（票 69：意愿按配置分键）。
func executeHooksRemove(in hooksSwitchInput, cfg Config, exe, cfgAbs string, reader *bufio.Reader, stdout, stderr io.Writer) int {
	path := settingsPath(in.Getenv)
	backupDir := DefaultHooksBackupDir()
	plan, err := planSettingsChange(path, "remove", exe, cfgAbs, backupDir)
	if err != nil {
		if isSettingsManualFallback(err) {
			printManualHooksConfig(stdout, exe, cfgAbs)
			fmt.Fprintf(stderr, "设置文件不是严格 JSON 或结构不支持（%s）：未修改，请手工移除上面的条目。\n", path)
			return 2
		}
		fmt.Fprintf(stderr, "读取设置文件失败：%v\n", err)
		return 1
	}
	if len(plan.Removed) == 0 {
		fmt.Fprintln(stdout, "未发现 Hermes 的 hook 条目，未改动设置文件。")
		return 0
	}
	code, written := confirmHooksPlan(in, plan, reader, backupDir, stdout, stderr)
	if written {
		if err := writeHooksChoice("declined", cfgAbs); err != nil {
			fmt.Fprintf(stderr, "记录选择失败：%v\n", err)
		}
	}
	return code
}

// ourEntryMapsInEvent 取某个事件数组里配置等于 cfgAbs 的 Hermes 条目对象
// （状态展示、加回核对与移除清单共用；别的配置的 Hermes 条目不算）。
func ourEntryMapsInEvent(hooks map[string]json.RawMessage, event, cfgAbs string) []map[string]json.RawMessage {
	raw, ok := hooks[event]
	if !ok {
		return nil
	}
	var groups []json.RawMessage
	if json.Unmarshal(raw, &groups) != nil {
		return nil
	}
	var out []map[string]json.RawMessage
	for _, g := range groups {
		var gm map[string]json.RawMessage
		if json.Unmarshal(g, &gm) != nil || gm == nil {
			continue
		}
		var entries []json.RawMessage
		if json.Unmarshal(gm["hooks"], &entries) != nil {
			continue
		}
		for _, e := range entries {
			var em map[string]json.RawMessage
			if json.Unmarshal(e, &em) != nil || em == nil || !isOurHookEntry(em) {
				continue
			}
			if cfg, ok := ourHookEntryConfig(em); !ok || !samePath(cfg, cfgAbs) {
				continue
			}
			out = append(out, em)
		}
	}
	return out
}

// samePath 比较两个路径是否指向同一个位置：忽略斜杠方向与大小写（票 66
// E2E 修复第 3 条；条目里写的是正斜杠路径，当前可执行文件路径在 Windows
// 上可能是反斜杠）。
func samePath(a, b string) bool {
	na := path.Clean(strings.ReplaceAll(strings.TrimSpace(a), `\`, `/`))
	nb := path.Clean(strings.ReplaceAll(strings.TrimSpace(b), `\`, `/`))
	return strings.EqualFold(na, nb)
}

// runHooksStatus 执行 status：输出五行——hook 已加/未加（只数本配置的条
// 目）、可执行文件在不在（与当前 exe 是否一致）、接入码是否已配置（来源）、
// 允许的文件夹清单、运行状态（票 69 运行锁探测）；另有其他配置的 Hermes 条
// 目时多一行。
func runHooksStatus(in hooksSwitchInput, cfg Config, exe string, stdout, stderr io.Writer) int {
	cfgAbs := absPath(in.ConfigPath)
	path := settingsPath(in.Getenv)
	hooks := map[string]json.RawMessage{}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		fmt.Fprintf(stderr, "读取设置文件失败：%v\n", err)
		return 1
	}
	var doc map[string]json.RawMessage
	if err == nil {
		parsed, perr := parseSettingsFile(raw)
		if perr == nil {
			perr = validateSettingsShape(parsed)
		}
		if perr != nil {
			printManualHooksConfig(stdout, exe, cfgAbs)
			fmt.Fprintf(stderr, "设置文件不是严格 JSON 或结构不支持（%s）：请手工处理。\n", path)
			return 2
		}
		doc = parsed
		hooks = parseHooksObject(doc["hooks"], true)
	}
	present := 0
	others := 0
	firstCmd := ""
	for _, spec := range hookEvents {
		entries := ourEntryMapsInEvent(hooks, spec.Event, cfgAbs)
		if len(entries) > 0 {
			present++
			if firstCmd == "" {
				for _, em := range entries {
					var command string
					if json.Unmarshal(em["command"], &command) != nil {
						continue
					}
					if parts, ok := parseHookCommand(command); ok {
						firstCmd = parts.Exe
						break
					}
				}
			}
		}
		others += len(otherHermesEntriesInEvent(hooks, spec.Event, cfgAbs))
	}
	line1 := fmt.Sprintf("hook: 未加（%d/4）", present)
	if present == len(hookEvents) {
		line1 = "hook: 已加（4/4）"
	}

	line2 := fmt.Sprintf("可执行文件: 未配置（当前 %s）", exe)
	if firstCmd != "" {
		_, statErr := os.Stat(firstCmd)
		switch {
		case statErr != nil:
			line2 = fmt.Sprintf("可执行文件: %s（不存在）", firstCmd)
		case !samePath(firstCmd, exe):
			line2 = fmt.Sprintf("可执行文件: %s（路径已变，重跑 add；当前 %s）", firstCmd, exe)
		default:
			line2 = fmt.Sprintf("可执行文件: %s（存在）", firstCmd)
		}
	}

	line3 := "接入码: 未配置"
	if token, source := loadHooksToken(cfg); token != "" {
		if source == "file" {
			line3 = fmt.Sprintf("接入码: 已配置（来源：文件 %s）", hooksTokenPath(cfg))
		} else {
			line3 = "接入码: 已配置（来源：agent.yaml）"
		}
	}

	line4 := "允许的文件夹: （无）"
	if len(cfg.Folders) > 0 {
		line4 = "允许的文件夹: " + strings.Join(cfg.Folders, "; ")
	}
	fmt.Fprintln(stdout, line1)
	fmt.Fprintln(stdout, line2)
	fmt.Fprintln(stdout, line3)
	fmt.Fprintln(stdout, line4)
	// 票 69：运行状态一行（锁被持有 = 在运行；判断不出如实说）。锁目录还
	// 不存在（这台机器从没在新版下跑过远程助手）时没有锁可探 → 未运行。
	lockState := LockUnknown
	if _, statErr := os.Stat(DefaultRunLockDir()); os.IsNotExist(statErr) {
		lockState = LockFree
	} else {
		lockState = ProbeRunLock(cfgAbs, DefaultRunLockDir())
	}
	lockLine := "运行状态: 无法判断"
	switch lockState {
	case LockHeld:
		lockLine = "运行状态: 运行中"
	case LockFree:
		lockLine = "运行状态: 未运行"
	}
	fmt.Fprintln(stdout, lockLine)
	if others > 0 {
		fmt.Fprintf(stdout, "另有 %d 条属于其他配置的 Hermes 条目（本次不统计、不改动）\n", others)
	}
	return 0
}

// otherHermesEntriesInEvent 取某个事件数组里配置不等于 cfgAbs 的 Hermes 条
// 目对象（状态展示的"另有 N 条属于其他配置"统计用）。
func otherHermesEntriesInEvent(hooks map[string]json.RawMessage, event, cfgAbs string) []map[string]json.RawMessage {
	raw, ok := hooks[event]
	if !ok {
		return nil
	}
	var groups []json.RawMessage
	if json.Unmarshal(raw, &groups) != nil {
		return nil
	}
	var out []map[string]json.RawMessage
	for _, g := range groups {
		var gm map[string]json.RawMessage
		if json.Unmarshal(g, &gm) != nil || gm == nil {
			continue
		}
		var entries []json.RawMessage
		if json.Unmarshal(gm["hooks"], &entries) != nil {
			continue
		}
		for _, e := range entries {
			var em map[string]json.RawMessage
			if json.Unmarshal(e, &em) != nil || em == nil || !isOurHookEntry(em) {
				continue
			}
			if cfg, ok := ourHookEntryConfig(em); ok && !samePath(cfg, cfgAbs) {
				out = append(out, em)
			}
		}
	}
	return out
}

// promptHooksSetup 是第一次启动问一次（票 66 方案 D；票 69 起意愿按配置
// 区分），位于版本门禁之后、开审计文件之前：没有加过 hook、也没有记录过
// 选择时，交互终端问一句；答 y 走与 --hooks add 同一套计划打印与确认，成
// 功写 added，答 N 写 declined（都按配置分键），取消（EOF）不写记录、下次
// 再问；stdin 不是终端时只打印一句提示、不写记录。返回是否真的问了（交互
// 且本配置未记录时）。
func promptHooksSetup(in hooksSetupInput, stdin io.Reader, stdout, stderr io.Writer) (asked bool) {
	if in.Getenv == nil {
		in.Getenv = os.Getenv
	}
	cfgAbs := absPath(in.ConfigPath)
	if _, recorded := readHooksChoice(cfgAbs, in.Getenv); recorded {
		return false
	}
	if settingsHasOurHooksFor(in.Getenv, cfgAbs) {
		return false
	}
	if !in.Interactive {
		printHooksAddHint(stdout)
		return false
	}
	reader := bufio.NewReader(stdin)
	fmt.Fprint(stdout, "要不要把 Hermes 的 hook 加进这台电脑的 Claude Code（只对允许的文件夹生效）[y/N] ")
	timeout := in.PromptTimeout
	if timeout <= 0 {
		timeout = hooksSetupPromptTimeout
	}
	type lineResult struct {
		line string
		err  error
	}
	ch := make(chan lineResult, 1)
	go func() {
		l, e := readLine(reader)
		ch <- lineResult{line: l, err: e}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var line string
	var err error
	select {
	case res := <-ch:
		line, err = res.line, res.err
	case <-timer.C:
		// 超时按没有回答处理：不写记录，只打印那句话，照常继续启动。
		printHooksAddHint(stdout)
		return false
	}
	if err != nil && line == "" {
		return true // EOF：取消，不写记录，下次再问
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans != "y" && ans != "yes" {
		if err := writeHooksChoice("declined", cfgAbs); err != nil {
			fmt.Fprintf(stderr, "记录选择失败：%v\n", err)
		}
		return true
	}
	cfg := in.Config
	if cfg.Server == "" {
		loaded, lerr := loadRelayConfig(in.ConfigPath)
		if lerr != nil {
			fmt.Fprintf(stderr, "配置错误：%v\n", lerr)
			return true
		}
		cfg = loaded
	}
	exe := in.Exe
	if exe == "" {
		exe = currentExePath()
	}
	exe = absPath(exe)
	sw := hooksSwitchInput{Action: "add", ConfigPath: in.ConfigPath, Getenv: in.Getenv, Exe: exe, Interactive: true}
	code, written := executeHooksAdd(sw, cfg, exe, cfgAbs, reader, stdout, stderr)
	if code == 0 && written {
		if err := writeHooksChoice("added", cfgAbs); err != nil {
			fmt.Fprintf(stderr, "记录选择失败：%v\n", err)
		}
	}
	return true
}
