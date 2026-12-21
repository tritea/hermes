// 本机安全策略（票 23，security-design §5 A 层）：代理是策略权威——服务器
// 与网页的一切输入按不可信处理。本文件收口纯逻辑：security 配置段的默认
// 值与封闭词汇、子进程环境净化（buildClaudeEnv）、代理侧风险分级
// （ClassifyRisk）、deny 规则命中、安全 spawn 参数（MCP 隔离 / settings
// 注入 ask/deny / 只读工具面）。CLI 事实全部对照 research/cli-capabilities
// 第 12 节（2026-12-13 实测），不凭记忆编参数。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"git.podcode.net/podcode/hermes/model"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 安全档位与封闭词汇（票 23，只增不改）。
const (
	SecurityModeOff      = "off"      // 不接受任何远程指令（急停语义，stop/interrupt 仍放行）
	SecurityModeObserve  = "observe"  // 只读：工具面收窄 + 非只读工具一律本机拒绝
	SecurityModeStandard = "standard" // 默认档：审批照常，红色按 red 配置
	SecurityModeStrict   = "strict"   // 严格档：红色一律禁止（强制 red=deny）

	SecurityRedAsk  = "ask"  // 红色走审批
	SecurityRedDeny = "deny" // 红色一律禁止

	SecurityLocalDeny  = "deny"  // 本机会话活跃时拒绝接管（票 22 守卫的开关，默认）
	SecurityLocalAllow = "allow" // 放行接管（本机守卫关闭）

	// RequireSigned 的封闭词汇（票 24，security-design §4.1，只增不改）：
	// all 是默认（全拦截 A 档）——未配对设备的控制指令与权限批准一律拒绝。
	SecuritySignAll             = "all"               // 全部指令 + 全部批准都要签名
	SecuritySignWriteAndApprove = "write_and_approve" // 全部批准；未配对可发只读聊天
	SecuritySignRedOnly         = "red_only"          // 仅红色批准要签名
	SecuritySignOff             = "off"               // 不要求（本机测试/显式降级）

	// DefaultMaxMessagesPerHour 是远程指令的滑动窗口限额（session.start +
	// message.send）；负数关闭（测试用）。
	DefaultMaxMessagesPerHour = 60

	// DefaultTranscriptWatchInterval 是 transcript 外部写入监视的轮询间隔
	// （票 33，spec 决策 41）：默认 5s——接管后的旧窗口写入最迟 5 秒出现在
	// 网页。0/负数关闭监视（测试逃生门与显式关停）；YAML 未写该键时由
	// loadConfig 落默认（Resolved 不碰它：零值必须保持“关闭”语义，测试直
	// 连构造 SessionConfig 时才有逃生门）。
	DefaultTranscriptWatchInterval = 5 * time.Second

	// DefaultTranscriptWatchProbation 是外部行判定的观察期默认（票 40，spec
	// 决策 48）：15s——续开后 CLI 自己写的合成行（stdout 事件滞后于
	// transcript 写入）在观察期内注册即静默；真实外部写入最迟 15s+一个轮
	// 询间隔浮出。零值 = 不设观察期（未知行当场判外部，测试直连逃生门）。
	DefaultTranscriptWatchProbation = 15 * time.Second
)

// DefaultAlwaysAsk 是默认强制询问清单（票 28，替代票 23 的整类四件套）：
// 只列高风险写法——普通命令与文件修改沿用用户在本机 Claude Code 里已有的
// 允许规则，不再每条都弹审批。规则经 --settings 的 ask 注入（research
// §12.2：所有来源合并、deny > ask > allow 求值，ask 顶过 allow）。
//
// 规则写法是 2026-12-13 用本机 claude 2.1.91 在临时目录实测后钉住的
// （验证方法见 docs/plan/deploy.md §5）：
//   - 精确串规则可强制弹 can_use_tool；
//   - `*` 只能出现在规则首/尾（前缀、后缀、首尾同时出现的子串匹配都实测
//     有效）；**中段 `*` 不生效**（"Bash(echo * X)" 对 "echo A X" 不弹），
//     所以清单里没有中段通配；
//   - 含 `|` 的规则不会命中含管道的命令（实测 `Bash(echo X | bash)` 在本机
//     allow Bash 下直接执行、不弹审批），因此“把下载内容直接交给 shell”
//     无法用 ask 规则强制，只能留在代理侧红色分级（收到审批时仍标红）；
//   - 文件工具的 `**` 跨目录 glob 实测有效（Edit(**/.env) 命中任意层级
//     绝对路径的 .env）。
//
// 用户仍可把 always_ask 显式写成整类（如 [Bash]）回到“每次都问”。
var DefaultAlwaysAsk = []string{
	// 递归删除（与 model.RequestRiskFlags 的四种写法对齐）
	"Bash(rm -rf *)", "Bash(rm -fr *)", "Bash(rm -r -f *)", "Bash(rm -f -r *)",
	// 强制推送（--force 任意位置；-f origin 简写）
	"Bash(*--force*)", "Bash(*-f origin*)",
	// 跳过 hooks 的提交
	"Bash(*--no-verify*)",
	// 提权：命令首段与复合命令中段都覆盖
	"Bash(sudo *)", "Bash(* sudo *)",
	// 敏感路径写入（Edit/Write 两类工具，任意层级）
	"Edit(**/.env)", "Write(**/.env)",
	"Edit(**/.ssh/**)", "Write(**/.ssh/**)",
	"Edit(**/.gnupg/**)", "Write(**/.gnupg/**)",
	"Edit(**/.claude/settings.json)", "Write(**/.claude/settings.json)",
}

// DefaultEnvAllow 是子进程环境的默认安全白名单（票 23，research §12.3 实测
// 结论）：OS 基准 + Claude 运行/认证基准。其余宿主机变量（AWS_*、
// GITHUB_TOKEN、DATABASE_URL、HERMES_* 等用户密钥）一律不继承。
var DefaultEnvAllow = []string{
	// OS 基准（Windows 丢这些会启动超时）
	"PATH", "HOME", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "SYSTEMROOT",
	"WINDIR", "COMSPEC", "PATHEXT", "SYSTEMDRIVE", "TEMP", "TMP", "TMPDIR",
	"APPDATA", "LOCALAPPDATA", "LANG", "LC_ALL", "TERM", "SHELL",
	// Claude 运行 / 认证基准（第三方网关与模型配置）
	"CLAUDE_CODE_GIT_BASH_PATH", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN",
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
	"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
}

// SecurityConfig 是代理配置的 security 段（YAML/flags，本机文件——网页不可
// 改，票 23）。
type SecurityConfig struct {
	Mode               string   `yaml:"mode"`                  // off | observe | standard | strict（默认 standard）
	AlwaysAsk          []string `yaml:"always_ask"`            // 强制询问清单（默认仅高风险写法；显式整类如 [Bash] 回到每次都问）
	Deny               []string `yaml:"deny"`                  // 工具/命令模式，直接拒绝不询问
	Red                string   `yaml:"red"`                   // ask | deny（默认 ask；strict 强制 deny）
	ServerFingerprint  string   `yaml:"server_fingerprint"`    // 服务器证书 SHA-256；非空则校验
	EnvAllow           []string `yaml:"env_allow"`             // 子进程环境白名单（空=默认基线）
	MCP                []string `yaml:"mcp"`                   // 远程会话可用的 MCP；空=不加载任何 MCP
	MaxSessions        int      `yaml:"max_sessions"`          // 并发会话上限（顶层未显式覆盖时生效）
	MaxMessagesPerHour int      `yaml:"max_messages_per_hour"` // 远程指令滑动窗口（默认 60；负数关闭）
	WhenLocalActive    string   `yaml:"when_local_active"`     // deny | allow（默认 deny，票 22 守卫的开关）
	// TranscriptWatchInterval 是 transcript 外部写入监视的轮询间隔（票 33）：
	// YAML 未写时 loadConfig 默认 5s；0/负数关闭（测试逃生门与显式关停）。
	TranscriptWatchInterval time.Duration `yaml:"transcript_watch_interval"`
	// TranscriptWatchProbation 是 transcript 外部写入监视的观察期（票 40，
	// spec 决策 48）：未知行挂起观察这么久仍未注册才判外部——续开后 CLI 自
	// 己写的合成行（stdout 事件滞后于 transcript 写入）不再被误判。YAML 未
	// 写时 loadConfig 默认 15s；零值 = 不设观察期（测试直连逃生门）。
	TranscriptWatchProbation time.Duration `yaml:"transcript_watch_probation"`
	// RequireSigned 是签名门禁档位（票 24，security-design §4.1）：空值由
	// Resolved 落默认 all（安全默认——未配对设备的指令与批准一律拒绝）。
	RequireSigned string `yaml:"require_signed"`
	// 票 24 的三个本机文件路径（CLI 缺省见 Default*File；测试与多实例部署
	// 可用 flags/YAML 重定向——绝不写进任何共享目录）。
	IdentityFile      string `yaml:"identity_file"`       // 本机身份密钥（0600）
	PairedDevicesFile string `yaml:"paired_devices_file"` // 已配对设备清单（0600）
	PairSessionFile   string `yaml:"pair_session_file"`   // 一次性配对会话（0600）
	AuditLog          string `yaml:"audit_log"`           // 本机审计 JSONL 路径（CLI 缺省 ~/.hermes-agent/audit.jsonl）
	PauseFile         string `yaml:"pause_file"`          // 本地急停哨兵路径（CLI 缺省 ~/.hermes-agent/paused）
}

// validateSecurity 校验封闭词汇（票 23）：mode / red / when_local_active 出
// 词汇即报错。空值放行——默认值由 Resolved 统一补齐（配置可以只写一半）。
func validateSecurity(sec SecurityConfig) error {
	switch sec.Mode {
	case "", SecurityModeOff, SecurityModeObserve, SecurityModeStandard, SecurityModeStrict:
	default:
		return fmt.Errorf("security.mode 必须是 off/observe/standard/strict，得到 %q", sec.Mode)
	}
	switch sec.Red {
	case "", SecurityRedAsk, SecurityRedDeny:
	default:
		return fmt.Errorf("security.red 必须是 ask/deny，得到 %q", sec.Red)
	}
	switch sec.WhenLocalActive {
	case "", SecurityLocalDeny, SecurityLocalAllow:
	default:
		return fmt.Errorf("security.when_local_active 必须是 deny/allow，得到 %q", sec.WhenLocalActive)
	}
	switch sec.RequireSigned {
	case "", SecuritySignAll, SecuritySignWriteAndApprove, SecuritySignRedOnly, SecuritySignOff:
	default:
		return fmt.Errorf("security.require_signed 必须是 all/write_and_approve/red_only/off，得到 %q", sec.RequireSigned)
	}
	return nil
}

// Resolved 返回补齐默认值后的副本（不可变约定：原配置不被改写）。
// strict 档强制红=禁止（票 23：严格档下红色操作即使已批准也不能执行）。
func (c SecurityConfig) Resolved() SecurityConfig {
	out := c
	if out.Mode == "" {
		out.Mode = SecurityModeStandard
	}
	if len(out.AlwaysAsk) == 0 {
		out.AlwaysAsk = append([]string(nil), DefaultAlwaysAsk...)
	}
	if out.Red == "" {
		out.Red = SecurityRedAsk
	}
	if out.WhenLocalActive == "" {
		out.WhenLocalActive = SecurityLocalDeny
	}
	// 票 24：签名门禁默认 all（安全默认——哪怕本机从未配置过 security 段，
	// 未配对设备的远程指令也进不来，先在电脑上配对才放行）。
	if out.RequireSigned == "" {
		out.RequireSigned = SecuritySignAll
	}
	if out.MaxMessagesPerHour == 0 {
		out.MaxMessagesPerHour = DefaultMaxMessagesPerHour
	}
	if len(out.EnvAllow) == 0 {
		out.EnvAllow = append([]string(nil), DefaultEnvAllow...)
	}
	if out.Mode == SecurityModeStrict {
		out.Red = SecurityRedDeny // strict 的本义：红色一律禁止
	}
	return out
}

// 风险分级封闭词汇（票 23，security-design §4.2）。
const (
	RiskGreen  = "green"  // 只读/对话
	RiskYellow = "yellow" // 可逆改动（走审批卡）
	RiskRed    = "red"    // 不可逆/出界/提权/未知能力
)

// 风险原因的封闭词汇（RiskFlags 之外的代理侧自有原因，只增不改）。
const (
	RiskReasonOutOfWhitelist = "out_of_whitelist"
	RiskReasonDisallowedMCP  = "disallowed_mcp"
)

// readOnlyTools 是只读内置工具（票 23）：observe 模式只放行这些。其余
// 工具一律按黄档走审批（ClassifyRisk 的兜底返回）——可逆改动与其余未知
// 能力不单列清单，避免与兜底行为漂移。
var readOnlyTools = map[string]bool{
	"Read": true, "Grep": true, "Glob": true, "WebSearch": true, "LSP": true,
}

// pathInputKeys 是携带路径参数的输入键（出界判定的观察点）。
var pathInputKeys = []string{"file_path", "path", "notebook_path"}

// ClassifyRisk 对一次工具调用做代理侧风险分级（票 23）：红色判定在本机，
// 不依赖服务器给的标记。规则顺序：
//  1. 未显式允许的 MCP 工具 → red（未知能力面）
//  2. model.RequestRiskFlags 命中（递归删除/强推/管道进 shell/sudo…）→ red
//  3. 编辑类路径出白名单 → red（相对路径按“会话 cwd 在白名单内”的等价
//     判定收口：join(任一根, 相对路径) 仍在白名单子树内即放行——cwd 恒在
//     白名单内，二者对子树归属的判定一致）
//  4. 只读内置工具 → green；可逆改动类与其余未知工具 → yellow（审批卡）
func ClassifyRisk(toolName string, input json.RawMessage, whitelist []string, allowedMCP []string) (string, []string) {
	var reasons []string
	// MCP 工具（mcp__<server>__<tool>）：服务器不在允许清单 → 红票。
	if server, ok := mcpServerName(toolName); ok && !containsFold(allowedMCP, server) {
		return RiskRed, append(reasons, RiskReasonDisallowedMCP)
	}
	// 高风险写法（单一事实源：model.RequestRiskFlags，票 23 要求复用）。
	if flags := model.RequestRiskFlags(toolName, input); len(flags) > 0 {
		return RiskRed, append(reasons, flags...)
	}
	// 路径出界：编辑类工具的路径字段逐个出白名单即红票。
	if pathOutsideWhitelist(input, whitelist) {
		return RiskRed, append(reasons, RiskReasonOutOfWhitelist)
	}
	if readOnlyTools[toolName] {
		return RiskGreen, nil
	}
	return RiskYellow, nil // 可逆改动与其余工具：审批卡
}

// mcpServerName 从 mcp__<server>__<tool> 里取服务器名；非 MCP 工具返回 false。
func mcpServerName(toolName string) (string, bool) {
	rest, ok := strings.CutPrefix(toolName, "mcp__")
	if !ok {
		return "", false
	}
	server, _, found := strings.Cut(rest, "__")
	if !found || server == "" {
		return "", false
	}
	return server, true
}

// pathOutsideWhitelist 报告编辑类输入里的路径是否出白名单（票 23）。相对
// 路径按“会话 cwd 在白名单内”等价判定（见 ClassifyRisk 注释）。
func pathOutsideWhitelist(input json.RawMessage, whitelist []string) bool {
	if len(whitelist) == 0 {
		return false // 无白名单（未配置目录）：不做出界判定，交由 spawn 门禁
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(input, &obj); err != nil {
		return false
	}
	for _, key := range pathInputKeys {
		raw, ok := obj[key]
		if !ok {
			continue
		}
		var p string
		if json.Unmarshal(raw, &p) != nil || p == "" {
			continue
		}
		if !pathInWhitelist(p, whitelist) {
			return true
		}
	}
	return false
}

// pathInWhitelist 判定一个路径是否落在白名单子树内：绝对路径直接用与服务器
// 同一把尺子（UnderWhitelist）；相对路径逐根 join 后判定（等价于“相对会话
// cwd 的逃逸检查”，cwd 恒在白名单内）。
func pathInWhitelist(p string, whitelist []string) bool {
	if filepath.IsAbs(p) {
		return agentserver.UnderWhitelist(p, whitelist)
	}
	for _, root := range whitelist {
		if agentserver.UnderWhitelist(filepath.Join(root, p), whitelist) {
			return true
		}
	}
	return false
}

// denyHit 报告一条 deny 规则是否命中一次工具调用（票 23）。规则形态：
//   - 裸工具名（"Bash"）：工具名全量拒绝（大小写不敏感）
//   - Tool(名字)（"Tool(Bash)"）：剥壳后同裸名
//   - 工具名(模式)（"Bash(git push)"）：只命中该工具且模式是命令/输入子串
func denyHit(rule, toolName string, input json.RawMessage) bool {
	name, pattern := splitDenyRule(rule)
	if name == "" {
		return false
	}
	if !strings.EqualFold(name, toolName) {
		return false
	}
	if pattern == "" {
		return true // 全量拒绝该工具
	}
	return inputContains(input, pattern)
}

// splitDenyRule 拆一条 deny 规则为（工具名, 模式）：Tool(x) 剥外层；带括号
// 的 "Bash(git push)" 拆出模式；裸名无模式。
func splitDenyRule(rule string) (string, string) {
	rule = strings.TrimSpace(rule)
	if inner, ok := strings.CutPrefix(rule, "Tool("); ok && strings.HasSuffix(inner, ")") {
		rule = strings.TrimSuffix(inner, ")") // CutPrefix 已剥 "Tool("，只差收尾括号
	}
	open := strings.Index(rule, "(")
	if open <= 0 || !strings.HasSuffix(rule, ")") {
		return rule, ""
	}
	name := rule[:open]
	pattern := rule[open+1 : len(rule)-1]
	if pattern == "" {
		return name, ""
	}
	return name, pattern
}

// inputContains 报告工具输入里是否含模式串：Bash 看命令文本；其余工具看
// 原样 JSON（子串匹配，宁可错拒不可漏放）。
func inputContains(input json.RawMessage, pattern string) bool {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(input, &obj); err == nil {
		if raw, ok := obj["command"]; ok {
			var cmd string
			if json.Unmarshal(raw, &cmd) == nil && strings.Contains(cmd, pattern) {
				return true
			}
		}
	}
	return strings.Contains(string(input), pattern)
}

// containsFold 大小写不敏感的包含判定（MCP 服务器名对账用）。
func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}
	return false
}

// —— 安全 spawn 参数（票 23，research §12） ——

// securitySpawn 是一次安全收窄的 spawn 附加物：args 追加在基础参数之后，
// tempDir 是本次生成的临时 JSON 文件目录（进程退出后整目录删除——Windows
// argv 双引号转义问题优先用文件路径传 JSON，research §12 工程注意）。
type securitySpawn struct {
	args    []string
	tempDir string
}

// cleanup 删除临时目录（幂等；nil 安全）。
func (s *securitySpawn) cleanup() {
	if s == nil || s.tempDir == "" {
		return
	}
	_ = os.RemoveAll(s.tempDir)
	s.tempDir = ""
}

// buildSecuritySpawn 按 security 配置组装工具面收窄参数（票 23）：
//   - MCP 清单为空 → --strict-mcp-config + 空 mcp-config（不加载任何 MCP，
//     含插件与企业配置里的全部服务器；research §12.1 实测 mcp_servers: []）
//   - always_ask / deny 非空或 MCP 隔离 → --settings 临时文件（ask 规则顶过
//     本机 allow；disableClaudeAiConnectors 一并关掉 claude.ai 连接器）
//   - observe 模式 → --tools Read,Grep,Glob（research §12.2 实测 init.tools
//     收缩为只读集合）
//   - deny 里的裸工具名 → --disallowedTools（模型侧不可见，不会生成 tool_use；
//     命令模式规则留在 settings deny——disallowedTools 只认裸名）
//
// 票 69：inboxAccept 为真时给这份只对该进程生效的 --settings 并入
// "crossSessionInbound": "accept"——远程助手自己起的对话自动接收网页插话的
// 收件箱消息（官方文档对无人值守的 -p 会话的要求），只影响这份临时文件，
// 不写用户级/项目级设置，用户自己开的窗口不受影响。并键的理由按版本门：
// 低于 MinInboxClaudeVersion 的 claude 二进制里没有这个键，遇到不认识的
// 设置项会怎样未核实，main 按 versionAtLeast(versionLine, MinInboxClaudeVersion)
// 算好才传真。
func buildSecuritySpawn(sec SecurityConfig, inboxAccept bool) (*securitySpawn, error) {
	sec = sec.Resolved()
	mcpIsolated := len(sec.MCP) == 0
	spawn := &securitySpawn{}

	if mcpIsolated {
		if err := spawn.writeArg("--mcp-config", []byte(`{"mcpServers":{}}`), "empty-mcp.json"); err != nil {
			return nil, err
		}
		spawn.args = append(spawn.args, "--strict-mcp-config")
	}

	// 票 69：inboxAccept 单独成立也要生成设置文件（否则 MCP 显式清单且没有
	// ask/deny 时 sec.args 为空，收件箱的 accept 就没地方放）。
	needSettings := len(sec.AlwaysAsk) > 0 || len(sec.Deny) > 0 || mcpIsolated || inboxAccept
	if needSettings {
		settings := map[string]any{
			"disableClaudeAiConnectors": true,
		}
		if inboxAccept {
			settings["crossSessionInbound"] = "accept"
		}
		perms := map[string]any{}
		if len(sec.AlwaysAsk) > 0 {
			perms["ask"] = append([]string(nil), sec.AlwaysAsk...)
		}
		if len(sec.Deny) > 0 {
			perms["deny"] = append([]string(nil), sec.Deny...)
		}
		if len(perms) > 0 {
			settings["permissions"] = perms
		}
		raw, err := json.Marshal(settings)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal security settings: %w", err)
		}
		if err := spawn.writeArg("--settings", raw, "sec-settings.json"); err != nil {
			return nil, err
		}
	}

	if sec.Mode == SecurityModeObserve {
		spawn.args = append(spawn.args, "--tools", "Read,Grep,Glob")
	}

	if bare := bareToolNames(sec.Deny); len(bare) > 0 {
		spawn.args = append(spawn.args, "--disallowedTools", strings.Join(bare, ","))
	}
	if len(spawn.args) == 0 {
		return nil, nil // 无收窄项：不生成临时目录、不追加参数
	}
	return spawn, nil
}

// writeArg 把一份 JSON 写进临时目录并以 <flag> <path> 追加进 args。
func (s *securitySpawn) writeArg(flag string, payload []byte, name string) error {
	if s.tempDir == "" {
		dir, err := os.MkdirTemp("", "hermes-claude-sec-*")
		if err != nil {
			return fmt.Errorf("failed to create security temp dir: %w", err)
		}
		s.tempDir = dir
	}
	path := filepath.Join(s.tempDir, name)
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		return fmt.Errorf("failed to write security file %s: %w", name, err)
	}
	s.args = append(s.args, flag, path)
	return nil
}

// bareToolNames 取 deny 规则里的裸工具名（无模式）：只有它们能进
// --disallowedTools；模式规则是输入级判定，留在 settings deny。
func bareToolNames(rules []string) []string {
	var out []string
	for _, rule := range rules {
		name, pattern := splitDenyRule(rule)
		if name == "" || pattern != "" {
			continue
		}
		out = append(out, name)
	}
	return out
}

// —— 子进程环境净化（票 23，research §12.3） ——

// buildClaudeEnv 按 allow 白名单过滤宿主环境（票 23）：allow 之外的变量一律
// 不继承（不再 os.Environ() 全量透传——用户环境里的全部密钥对 claude 及其
// 跑的每条命令可见）。allow 条目支持：
//   - 精确键名（Windows 上大小写不敏感）
//   - "前缀*"（如 FAKE_CLAUDE_*，测试需要透传假 claude 的行为开关）
//   - "*"（全放行，仅测试环境使用）
//
// 固定注入 DISABLE_AUTOUPDATER=1（长会话中途版本漂移会让协议失控）与
// CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1（让 claude 派生的 Bash/hook 子进程二次
// 剥离凭据，research §12.3）。
func buildClaudeEnv(hostEnv []string, allow []string) []string {
	fold := runtime.GOOS == "windows" // Windows 环境变量名大小写不敏感
	out := make([]string, 0, len(hostEnv)+3)
	for _, entry := range hostEnv {
		key, _, _ := strings.Cut(entry, "=")
		if envKeyAllowed(key, allow, fold) {
			out = append(out, entry)
		}
	}
	// 票 66：HERMES_AGENT_SESSION=1 标记远程助手自己起的进程，转发 hook 第一
	// 道判断据此整段跳过（用户自己配的其他 hook 不受影响）。
	for _, fixed := range []string{"DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1", hookSessionEnv + "=1"} {
		fixedKey, _, _ := strings.Cut(fixed, "=")
		if !envKeyAllowed(fixedKey, allow, fold) || !envHas(out, fixedKey, fold) {
			out = append(out, fixed)
		}
	}
	return out
}

// envKeyAllowed 报告一个键是否被 allow 放行。
func envKeyAllowed(key string, allow []string, fold bool) bool {
	for _, rule := range allow {
		switch {
		case rule == "*":
			return true
		case strings.HasSuffix(rule, "*"):
			prefix := strings.TrimSuffix(rule, "*")
			if fold {
				if strings.HasPrefix(strings.ToLower(key), strings.ToLower(prefix)) {
					return true
				}
			} else if strings.HasPrefix(key, prefix) {
				return true
			}
		case fold:
			if strings.EqualFold(key, rule) {
				return true
			}
		default:
			if key == rule {
				return true
			}
		}
	}
	return false
}

// envHas 报告环境切片里是否已有某键（去重用）。
func envHas(env []string, key string, fold bool) bool {
	for _, entry := range env {
		k, _, _ := strings.Cut(entry, "=")
		if fold {
			if strings.EqualFold(k, key) {
				return true
			}
		} else if k == key {
			return true
		}
	}
	return false
}

// —— 通道门禁（票 23：明文 ws 与证书指纹） ——

// validateServerTransport 校验代理通道地址（票 23）：明文 ws:// 只允许
// loopback（本地开发/测试）；非 loopback 必须 wss——中间人可冒充服务器下发
// 指令，明文通道到公网地址结构性排除。
func validateServerTransport(wsURL string) error {
	rest, isWS := strings.CutPrefix(wsURL, "ws://")
	if !isWS {
		return nil // wss（以及归一前的其他 scheme）不在此拦
	}
	host := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		host = rest[:i]
	}
	h, _, err := splitHostPort(host)
	if err != nil {
		h = strings.Trim(host, "[]")
	}
	if isLoopbackHost(h) {
		return nil
	}
	return fmt.Errorf("明文 ws:// 仅允许本机回环地址；远程地址 %s 必须使用 wss://", h)
}

// isLoopbackHost 报告主机是否本机回环：localhost 名义或回环 IP（127/8 与 ::1）。
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") || host == "localhost.localdomain" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// splitHostPort 拆 host:port（IPv6 带方括号）；无端口返回错误由调用方兜底。
func splitHostPort(hostPort string) (string, string, error) {
	if i := strings.LastIndex(hostPort, ":"); i >= 0 {
		h, p := hostPort[:i], hostPort[i+1:]
		h = strings.Trim(h, "[]")
		if p != "" && isAllDigits(p) {
			return h, p, nil
		}
	}
	return hostPort, "", errors.New("no port")
}

// isAllDigits 报告字符串是否全为数字。
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// normalizeFingerprint 归一证书指纹：剥冒号/空白、转小写（部署者可能从
// openssl 输出里复制带冒号的展示形态）。
func normalizeFingerprint(fp string) string {
	var b strings.Builder
	for _, r := range fp {
		switch {
		case r == ':' || r == ' ' || r == '\t' || r == '\n' || r == '\r':
		default:
			b.WriteRune(r)
		}
	}
	return strings.ToLower(b.String())
}

// sha256Hex 计算数据的 SHA-256 hex（证书指纹与测试共用）。
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
