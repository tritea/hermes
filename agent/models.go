// 对话可选模型与推理强度（票 58，spec 决策 66）：agent.yaml 的 models
// 段、启动校验、清单构建与“真实模型名”标签解析。清单随 whitelist.announce
// 上报（增字段，不增帧型），取值由代理本机按这份清单校验（本地权威）。
//
// 标签是尽力而为（只影响展示，不影响行为）：同一档位在不同项目里可能解析
// 成不同名字（项目级 .claude/settings.json 不参与，清单按助手上报、没有
// cwd）；CLI 内置映射不可查询。解析顺序见 resolveTierLabel /
// resolveDefaultModelLabel 的注释。
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 默认档位与缺省标签（spec 决策 66：Claude Code 的三个档位 + “默认”）。
var defaultModelTiers = []string{"haiku", "sonnet", "opus"}

// defaultModelLabel 是解析不到真实模型名时的“默认”标签。
const defaultModelLabel = "默认（这台电脑的 Claude Code 默认）"

// errModelNotAllowed 是代理侧拒绝取值的错误（错误帧的错误码）。
var errModelNotAllowed = errors.New(agentserver.AgentRejectModelNotAllowed)

// CustomModel 是 agent.yaml 里的一条自定义模型：id 是 --model 的原样值，
// label 是展示名（缺省回退 id）。
type CustomModel struct {
	ID    string `yaml:"id"`
	Label string `yaml:"label"`
}

// ModelsConfig 是 agent.yaml 的 models 段（票 58）。指针字段区分“没写”与
// “显式写空”：tiers: [] / efforts: [] 表示清单里一个档位/推理强度都没有；
// 整段不写（指针为 nil）用内置默认。include_default 不写 = false——网页的
// “默认”选项不依赖清单条目，用户选它时不传 model（走 models.default）。
type ModelsConfig struct {
	Default        string        `yaml:"default"`         // 新对话缺省项（清单内 id）；空 = 不带 --model
	DefaultEffort  string        `yaml:"default_effort"`  // 新对话缺省推理强度；空 = 不带
	IncludeDefault *bool         `yaml:"include_default"` // 清单里是否额外保留“默认”项（缺省 false）
	Tiers          *[]string     `yaml:"tiers"`           // 保留哪些 Claude Code 档位（顺序即展示顺序）
	Efforts        *[]string     `yaml:"efforts"`         // 允许的推理强度
	Custom         []CustomModel `yaml:"custom"`          // 自定义模型（id 是 --model 原样值）
}

// Resolved 返回补齐默认值后的副本（不可变约定：原配置不被改写）。
func (c ModelsConfig) Resolved() ModelsConfig {
	out := c
	if out.IncludeDefault == nil {
		no := false
		out.IncludeDefault = &no
	}
	if out.Tiers == nil {
		tiers := append([]string(nil), defaultModelTiers...)
		out.Tiers = &tiers
	} else {
		tiers := append([]string(nil), (*out.Tiers)...)
		out.Tiers = &tiers
	}
	if out.Efforts == nil {
		efforts := append([]string(nil), agentserver.EffortLevels...)
		out.Efforts = &efforts
	} else {
		efforts := append([]string(nil), (*out.Efforts)...)
		out.Efforts = &efforts
	}
	out.Custom = append([]CustomModel(nil), c.Custom...)
	return out
}

// includeDefault 报告清单里是否保留“默认”项（已 Resolved）。
func (c ModelsConfig) includeDefault() bool {
	return c.IncludeDefault != nil && *c.IncludeDefault
}

// tiers 取档位清单（已 Resolved）。
func (c ModelsConfig) tiers() []string {
	if c.Tiers == nil {
		return nil
	}
	return *c.Tiers
}

// efforts 取推理强度清单（已 Resolved）。
func (c ModelsConfig) efforts() []string {
	if c.Efforts == nil {
		return nil
	}
	return *c.Efforts
}

// hasModel 报告 id 是否在清单的档位或自定义模型里（不含 default）。
func (c ModelsConfig) hasModel(id string) bool {
	for _, tier := range c.tiers() {
		if tier == id {
			return true
		}
	}
	for _, custom := range c.Custom {
		if custom.ID == id {
			return true
		}
	}
	return false
}

// validateModels 在启动时校验 models 段（与 validateSecurity 同款：出错即
// 拒绝启动）。规则见 plan §2.1：档位名语法、推理强度封闭词汇、default 必须
// 在清单里、自定义 id 语法/唯一/不与档位或 default 撞名、label ≤60 字。
func validateModels(cfg ModelsConfig) error {
	res := cfg.Resolved()
	seenTiers := map[string]bool{}
	for _, tier := range res.tiers() {
		if !agentserver.IsValidTierName(tier) {
			return fmt.Errorf("models.tiers 里的档位名不合法：%q（小写字母开头，只含 a-z 0-9 -，最长 32）", tier)
		}
		if seenTiers[tier] {
			return fmt.Errorf("models.tiers 里的档位重复：%q", tier)
		}
		seenTiers[tier] = true
	}
	seenEfforts := map[string]bool{}
	for _, effort := range res.efforts() {
		if !agentserver.IsEffortLevel(effort) {
			return fmt.Errorf("models.efforts 里的推理强度不合法：%q（只允许 low/medium/high/max）", effort)
		}
		if seenEfforts[effort] {
			return fmt.Errorf("models.efforts 里的推理强度重复：%q", effort)
		}
		seenEfforts[effort] = true
	}
	if res.DefaultEffort != "" && !seenEfforts[res.DefaultEffort] {
		return fmt.Errorf("models.default_effort 不在 models.efforts 里：%q", res.DefaultEffort)
	}
	seenCustom := map[string]bool{}
	for _, custom := range res.Custom {
		if !agentserver.IsValidModelID(custom.ID) {
			return fmt.Errorf("models.custom 的 id 不合法：%q（字母数字开头，只含 A-Za-z0-9._:@[]-，最长 128）", custom.ID)
		}
		if custom.ID == agentserver.ModelDefault || seenTiers[custom.ID] {
			return fmt.Errorf("models.custom 的 id 与保留值或档位撞名：%q", custom.ID)
		}
		if seenCustom[custom.ID] {
			return fmt.Errorf("models.custom 的 id 重复：%q", custom.ID)
		}
		seenCustom[custom.ID] = true
		if utf8.RuneCountInString(custom.Label) > 60 {
			return fmt.Errorf("models.custom 的 label 超过 60 字：%q", custom.Label)
		}
	}
	if res.Default != "" && !res.hasModel(res.Default) {
		return fmt.Errorf("models.default 不在清单里：%q（必须是档位、自定义 id 或 default）", res.Default)
	}
	if res.Default == agentserver.ModelDefault && !res.includeDefault() {
		return fmt.Errorf("models.default 是 default 但 models.include_default 为 false")
	}
	return nil
}

// resolveModelChoice 把帧/请求里的取值折成实际参数（票 58）：空 model 用
// models.default，仍空按 default；default 表示不带 --model；其余必须在清单
// 里。空 effort 用 default_effort；非空必须在 efforts 里。违规回
// errModelNotAllowed（错误帧的错误码）。
func (m *SessionManager) resolveModelChoice(frameModel, frameEffort string) (string, string, error) {
	res := m.cfg.Models.Resolved()
	model := strings.TrimSpace(frameModel)
	if model == "" {
		model = res.Default
	}
	switch {
	case model == "":
		// 帧没带、配置也没有缺省（老服务器/老客户端）：不带 --model。这是
		// “未指定”，不是用户选了“默认”——即使 include_default=false 也放行
		// （兼容期老服务端发不出取值）。
		model = agentserver.ModelDefault
	case model == agentserver.ModelDefault:
		if !res.includeDefault() {
			return "", "", errModelNotAllowed
		}
	case !res.hasModel(model):
		return "", "", errModelNotAllowed
	}
	effort := strings.TrimSpace(frameEffort)
	if effort == "" {
		effort = res.DefaultEffort
	}
	if effort != "" && !containsValue(res.efforts(), effort) {
		return "", "", errModelNotAllowed
	}
	return model, effort, nil
}

// modelArgs 组装 --model / --effort 参数（票 58）：空或 default 不带
// --model；空 effort 不带 --effort。返回值直接追加在 claudeArgs 之后。
func modelArgs(model, effort string) []string {
	var args []string
	if model != "" && model != agentserver.ModelDefault {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	return args
}

// settingsFile 是 Claude Code settings.json 里参与标签解析的两个键。
type settingsFile struct {
	Env   map[string]string `json:"env"`
	Model string            `json:"model"`
}

// modelLabelSources 是标签解析的输入（已从环境与两个 settings 文件折好）。
type modelLabelSources struct {
	Env     []string
	Fold    bool // Windows 环境变量名大小写不敏感
	User    settingsFile
	Managed settingsFile
}

// loadModelLabelSources 读取子进程实际会拿到的环境与两级 settings 文件：
// 用户 settings（CLAUDE_CONFIG_DIR/settings.json 或 ~/.claude/settings.json）
// 与管理级 settings（Windows C:/ProgramData/ClaudeCode/managed-settings.json，
// 其余 /etc/claude-code/managed-settings.json）。读不到/解析不了按不存在
// 处理并记一条 Info（标签只是增强，不拖垮启动）。
func loadModelLabelSources(env []string, log *slog.Logger) modelLabelSources {
	if log == nil {
		log = slog.Default()
	}
	goos := runtime.GOOS
	fold := goos == "windows"
	home, _ := os.UserHomeDir()
	userPath := userSettingsPath(envValue(env, "CLAUDE_CONFIG_DIR", fold), home, goos)
	managedPath := managedSettingsPath(goos, os.Getenv("ProgramData"))
	return modelLabelSources{
		Env:     env,
		Fold:    fold,
		User:    loadSettingsFile(userPath, log),
		Managed: loadSettingsFile(managedPath, log),
	}
}

// userSettingsPath 取用户 settings.json 路径：CLAUDE_CONFIG_DIR 非空时用它，
// 否则 ~/.claude/settings.json。
func userSettingsPath(configDir, home, goos string) string {
	if configDir != "" {
		return filepath.Join(configDir, "settings.json")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "settings.json")
}

// managedSettingsPath 取管理级 settings.json 路径（平台固定位置）。
func managedSettingsPath(goos, programData string) string {
	if goos == "windows" {
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return filepath.Join(programData, "ClaudeCode", "managed-settings.json")
	}
	return "/etc/claude-code/managed-settings.json"
}

// loadSettingsFile 尽力读取一份 settings.json；缺失/畸形返回零值并记 Info。
func loadSettingsFile(path string, log *slog.Logger) settingsFile {
	if path == "" {
		return settingsFile{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Info("model label settings unreadable, using fallbacks", "path", path, "err", err)
		}
		return settingsFile{}
	}
	var out settingsFile
	if err := json.Unmarshal(raw, &out); err != nil {
		log.Info("model label settings malformed, using fallbacks", "path", path, "err", err)
		return settingsFile{}
	}
	return out
}

// envValue 从环境切片取一个键的值（Windows 大小写不敏感）。
func envValue(env []string, key string, fold bool) string {
	for _, entry := range env {
		k, v, _ := strings.Cut(entry, "=")
		if k == key || (fold && strings.EqualFold(k, key)) {
			return v
		}
	}
	return ""
}

// settingsEnvValue 从 settings 的 env 映射取值（Windows 大小写不敏感）。
func settingsEnvValue(sf settingsFile, key string, fold bool) string {
	if fold {
		for k, v := range sf.Env {
			if strings.EqualFold(k, key) {
				return v
			}
		}
		return ""
	}
	return sf.Env[key]
}

// resolveTierLabel 解析一个档位的展示名（plan §2.2，从高到低取第一个命中）：
//  1. 子进程环境 ANTHROPIC_DEFAULT_<T>_MODEL
//  2. 用户 settings 的 env 同名键
//  3. 管理级 settings 的 env 同名键
//  4. 都没有 → 标签 = 别名本身（CLI 内置映射不可查询）
func resolveTierLabel(tier string, sources modelLabelSources) string {
	key := "ANTHROPIC_DEFAULT_" + strings.ToUpper(tier) + "_MODEL"
	if v := envValue(sources.Env, key, sources.Fold); v != "" {
		return v
	}
	if v := settingsEnvValue(sources.User, key, sources.Fold); v != "" {
		return v
	}
	if v := settingsEnvValue(sources.Managed, key, sources.Fold); v != "" {
		return v
	}
	return tier
}

// resolveDefaultModelLabel 解析“默认”项的展示名（plan §2.2）：
// 环境 ANTHROPIC_MODEL > 用户 env > 管理级 env > 用户 model 键 > 管理级
// model 键；都没有返回空串（调用方用 defaultModelLabel）。
func resolveDefaultModelLabel(sources modelLabelSources) string {
	if v := envValue(sources.Env, "ANTHROPIC_MODEL", sources.Fold); v != "" {
		return v
	}
	if v := settingsEnvValue(sources.User, "ANTHROPIC_MODEL", sources.Fold); v != "" {
		return v
	}
	if v := settingsEnvValue(sources.Managed, "ANTHROPIC_MODEL", sources.Fold); v != "" {
		return v
	}
	if sources.User.Model != "" {
		return sources.User.Model
	}
	return sources.Managed.Model
}

// offeredModels 构建上报清单（顺序 = 默认 + 档位 + 自定义）。标签解析不到
// 真实名时退回别名；自定义模型 label 缺省回退 id。
func (c ModelsConfig) offeredModels(sources modelLabelSources) []agentserver.OfferedModel {
	res := c.Resolved()
	out := make([]agentserver.OfferedModel, 0, len(res.tiers())+len(res.Custom)+1)
	if res.includeDefault() {
		label := defaultModelLabel
		if name := resolveDefaultModelLabel(sources); name != "" {
			label = "默认（当前：" + name + "）"
		}
		out = append(out, agentserver.OfferedModel{ID: agentserver.ModelDefault, Label: label})
	}
	for _, tier := range res.tiers() {
		out = append(out, agentserver.OfferedModel{ID: tier, Label: resolveTierLabel(tier, sources)})
	}
	for _, custom := range res.Custom {
		label := custom.Label
		if label == "" {
			label = custom.ID
		}
		out = append(out, agentserver.OfferedModel{ID: custom.ID, Label: label})
	}
	return out
}

// announceDefaults 取 whitelist.announce 的 default_model/default_effort：
// 配置的原样值（空 = 不指定；网页的初始值据此回退）。
func (c ModelsConfig) announceDefaults() (model, effort string) {
	return c.Default, c.DefaultEffort
}

// containsValue 报告切片里是否有该值。
func containsValue(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
