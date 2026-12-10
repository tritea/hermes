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
	Server      string   `yaml:"server"`       // 服务器地址（http(s) 或 ws(s)）
	Token       string   `yaml:"token"`        // 代理 Token 明文（hermes_…）
	Folders     []string `yaml:"folders"`      // 白名单目录（可重复/--folder）
	MaxSessions int      `yaml:"max_sessions"` // 并发会话上限
	ClaudePath  string   `yaml:"claude_path"`  // claude 可执行文件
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
