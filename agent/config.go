// 代理配置（票 02）：flags 为主、可选 YAML 为缺省。优先级：flags > YAML >
// 默认值。YAML 复用 pkg/config 的同一把尺子（UTF-8 BOM 容错），但代理的
// 配置面与服务器不同，独立一个结构——不 import 服务器的 Config。
package main

import (
	"bytes"
	"fmt"
	"os"

	"go.yaml.in/yaml/v3"
)

// 代理配置的默认值（spec 3 决策 9：并发会话默认 3；research：claude 在 PATH）。
const (
	DefaultMaxSessions = 3
	DefaultClaudePath  = "claude"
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
}

// loadConfig 装配配置：默认值 → YAML（可选）→ flags 覆盖。flags 用零值
// 表示“未提供”（路径类空串、数值 0），由调用方保证只传非零覆盖。
func loadConfig(path string, overrides Config) (Config, error) {
	cfg := Config{
		MaxSessions: DefaultMaxSessions,
		ClaudePath:  DefaultClaudePath,
	}
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("failed to read config %s: %w", path, err)
		}
		// WHY 剥 BOM：Windows 编辑器常存 UTF-8 BOM，YAML 解析认不出第一个键。
		if err := yaml.Unmarshal(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")), &cfg); err != nil {
			return cfg, fmt.Errorf("failed to parse config %s: %w", path, err)
		}
	}
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = DefaultMaxSessions
	}
	if cfg.ClaudePath == "" {
		cfg.ClaudePath = DefaultClaudePath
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
