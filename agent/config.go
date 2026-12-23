// 代理配置（票 02）：flags 为主、可选 YAML 为缺省。优先级：flags > YAML >
// 默认值。YAML 复用 pkg/config 的同一把尺子（UTF-8 BOM 容错），但代理的
// 配置面与服务器不同，独立一个结构——不 import 服务器的 Config。
package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"go.yaml.in/yaml/v3"
)

// 代理配置的默认值（spec 3 决策 9：并发会话默认 3；research：claude 在 PATH）。
const (
	DefaultMaxSessions = 3
	DefaultClaudePath  = "claude"
	// DefaultIdleExitMinutes 是 sessions.idle_exit_minutes 的默认值（票 75）：
	// 一轮 result 后空闲 10 分钟自动退场；显式写 0 关闭该功能（保持常驻）。
	DefaultIdleExitMinutes = 10
)

// Config 是 hermes-agent 的运行配置。
type Config struct {
	Server      string         `yaml:"server"`       // 服务器地址（http(s) 或 ws(s)）
	Token       string         `yaml:"token"`        // 代理 Token 明文（hermes_…）
	Folders     []string       `yaml:"folders"`      // 白名单目录（可重复/--folder）
	MaxSessions int            `yaml:"max_sessions"` // 并发会话上限
	ClaudePath  string         `yaml:"claude_path"`  // claude 可执行文件
	Security    SecurityConfig `yaml:"security"`     // 本机安全策略（票 23，网页不可改）
	// Models 是可选模型与推理强度清单（票 58）：本机文件，网页与服务器都
	// 改不了；整段不写 = 内置默认（三个档位 + “默认” + 四档推理强度）。
	Models ModelsConfig `yaml:"models"`
	// Hooks 是转发 hook 用的接入码配置（票 66）：只上报用途的接入码，与代
	// 理自己的 token 分开；不参与代理通道认证。
	Hooks HooksConfig `yaml:"hooks"`
	// Sessions 是会话行为配置（票 75）：网页这边进程的短进程化。
	Sessions SessionsConfig `yaml:"sessions"`
}

// SessionsConfig 是 agent.yaml 的 sessions 段（票 75）：空闲自动退场。
type SessionsConfig struct {
	// IdleExitMinutes 是一轮 result 后空闲多少分钟自动退场（关 stdin 让
	// claude 进程干净退出，下一条消息照常自动续开）。0 = 关闭该功能（进
	// 程保持常驻，既有行为）；负数按 0 处理（同样关闭——不为“关掉一个已
	// 关闭的功能”拒绝启动整台代理）。
	IdleExitMinutes int `yaml:"idle_exit_minutes"`
}

// HooksConfig 是 agent.yaml 的 hooks 段（票 66）：接入码明文或接入码文件
// 路径（缺省 ~/.hermes-agent/hooks_token，0600）。两处都不打印、不进日志、
// 不进审计、不进 Claude Code 的设置文件。
type HooksConfig struct {
	Token     string `yaml:"token"`      // hooks 用途的接入码明文（hermes_…，purpose=hooks）
	TokenFile string `yaml:"token_file"` // 接入码文件路径（可选；多实例与测试用）
}

// decodeConfig 读配置文件（可选）、剥 BOM、落默认值与词汇校验（票 66 从
// loadConfig 抽出）：不做 server/token 必填，供 loadConfig 与转发 hook 的
// loadRelayConfig 共用。
func decodeConfig(path string) (Config, error) {
	cfg := Config{
		MaxSessions: DefaultMaxSessions,
		ClaudePath:  DefaultClaudePath,
		// 票 75：默认值先落、YAML 覆盖——键不写 = 默认 10，显式写 0 才是
		// “关闭该功能”（与 MaxSessions 的落法同型）。
		Sessions: SessionsConfig{IdleExitMinutes: DefaultIdleExitMinutes},
	}
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("failed to read config %s: %w", path, err)
		}
		// WHY 剥 BOM：Windows 编辑器常存 UTF-8 BOM，YAML 解析认不出第一个键。
		if err := yaml.Unmarshal(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")), &cfg); err != nil {
			// 不把 yaml 库的原始错误文本带出去：类型不对时它会原样引用配置
			// 里的值（可能包括 hooks 接入码），而错误会写到 stderr 被界面看到。
			return cfg, fmt.Errorf("failed to parse config %s: %s", path, sanitizeYAMLError(err))
		}
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = DefaultMaxSessions
	}
	if cfg.ClaudePath == "" {
		cfg.ClaudePath = DefaultClaudePath
	}
	// 票 75：负数按 0 处理（关闭）。
	if cfg.Sessions.IdleExitMinutes < 0 {
		cfg.Sessions.IdleExitMinutes = 0
	}
	// 票 33：transcript 监视间隔未配置时落默认 5s。默认在 loadConfig 落而
	// 不是 Resolved：0/负数的“关闭”语义必须对直连构造 SessionConfig 的测
	// 试保持（逃生门），Resolved 不碰它。
	if cfg.Security.TranscriptWatchInterval == 0 {
		cfg.Security.TranscriptWatchInterval = DefaultTranscriptWatchInterval
	}
	// 票 40：外部行判定的观察期未配置时落默认 15s。与监视间隔同一模式：默
	// 认在 loadConfig 落而不是 Resolved——零值 = 不设观察期（未知行当场判外
	// 部），测试直连构造 SessionConfig 时才有逃生门。
	if cfg.Security.TranscriptWatchProbation == 0 {
		cfg.Security.TranscriptWatchProbation = DefaultTranscriptWatchProbation
	}
	// 封闭词汇校验（票 23）：mode/red/when_local_active 出词汇即拒绝启动。
	if err := validateSecurity(cfg.Security); err != nil {
		return cfg, err
	}
	// 票 58：模型清单的启动校验（与 security 同款——配置错了就拒绝启动，
	// 不留一份半可用的清单给远程用户挑）。
	if err := validateModels(cfg.Models); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// loadRelayConfig 读转发 hook 用的配置（票 66）：与 loadConfig 同一套解析
// 与校验，只要求 server 非空，不要求代理 Token（转发只用 hooks 用途的接
// 入码，代理自己的接入码不参与）。
func loadRelayConfig(path string) (Config, error) {
	cfg, err := decodeConfig(path)
	if err != nil {
		return cfg, err
	}
	if cfg.Server == "" {
		return cfg, fmt.Errorf("缺少服务器地址：--config 或配置文件的 server 键")
	}
	if path != "" {
		baseDir := filepath.Dir(absPath(path))
		cfg.Hooks.TokenFile = resolveRelConfigPath(baseDir, cfg.Hooks.TokenFile)
		cfg.Security.AuditLog = resolveRelConfigPath(baseDir, cfg.Security.AuditLog)
	}
	return cfg, nil
}

// yamlLineRe 从 yaml 库错误文本里只取行号（票 66 审查项 6）。
var yamlLineRe = regexp.MustCompile(`line (\d+)`)

// sanitizeYAMLError 把 yaml 解析错误收敛成“行号或无行号”的说明：不包含
// 出错的原始值（错误文本里的值可能是接入码）。
func sanitizeYAMLError(err error) string {
	if m := yamlLineRe.FindStringSubmatch(err.Error()); len(m) == 2 {
		return "YAML 解析失败（第 " + m[1] + " 行）"
	}
	return "YAML 解析失败（无行号）"
}

// resolveRelConfigPath 把配置里的相对路径按 agent.yaml 所在目录解析成绝对
// 路径（转发进程的工作目录是对话的项目目录，相对路径绝不能落到项目里）。
func resolveRelConfigPath(baseDir, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(baseDir, p)
}

// loadConfig 装配配置：默认值 → YAML（可选）→ flags 覆盖。flags 用零值
// 表示“未提供”（路径类空串、数值 0），由调用方保证只传非零覆盖。
func loadConfig(path string, overrides Config) (Config, error) {
	cfg, err := decodeConfig(path)
	if err != nil {
		return cfg, err
	}
	// security.max_sessions 在顶层未显式覆盖时生效（票 23）：flags > 顶层
	// YAML > security.max_sessions > 默认 3。顶层为 0 说明没写（YAML 里
	// max_sessions 与 security.max_sessions 都空），此时 security 段兜底。
	if overrides.MaxSessions == 0 && cfg.Security.MaxSessions > 0 {
		cfg.MaxSessions = cfg.Security.MaxSessions
	}
	if overrides.Server != "" {
		cfg.Server = overrides.Server
	}
	if overrides.Token != "" {
		cfg.Token = overrides.Token
	}
	if len(overrides.Folders) > 0 {
		cfg.Folders = overrides.Folders
	}
	if overrides.MaxSessions > 0 {
		cfg.MaxSessions = overrides.MaxSessions
	}
	if overrides.ClaudePath != "" {
		cfg.ClaudePath = overrides.ClaudePath
	}
	if cfg.Server == "" {
		return cfg, fmt.Errorf("缺少服务器地址：--server 或配置文件的 server 键")
	}
	if cfg.Token == "" {
		return cfg, fmt.Errorf("缺少代理 Token：--token 或配置文件的 token 键")
	}
	return cfg, nil
}
