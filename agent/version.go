// 版本门禁（票 02、spec 3 决策 12、research 第 9 节）：代理启动时跑
// claude --version，解析失败或低于最低版本就拒绝启动——CLI 自动更新可能
// 改变 stream-json 协议，门禁是代理与 CLI 契约的唯一守卫。
package main

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// MinClaudeVersion 是代理支持的最低 CLI 版本（research 调研时的本机版本）。
const MinClaudeVersion = "2.1.91"

// MinInboxClaudeVersion 是会话收件箱（票 69）的版本门：原生 Windows 要
// 2.1.234+（macOS/Linux 是 2.1.224，本机只有 Windows，按 234 统一）。不够
// 这个版本的 claude 不导出 CLAUDE_CODE_MESSAGING_* 环境变量、也不认识
// crossSessionInbound 设置键——收件箱快路（条目记录、投递、--settings 并
// 键）全部按这个门决定；不够时转发 hook 拿不到地址自然不写条目，投递照旧
// 退回 hook 通道。
const MinInboxClaudeVersion = "2.1.234"

// claudeVersion 跑 claude --version 并返回原始输出（首行）。
func claudeVersion(ctx context.Context, claudePath string) (string, error) {
	cmd := exec.CommandContext(ctx, claudePath, "--version")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("failed to run %s --version: %w", claudePath, err)
	}
	line := strings.TrimSpace(string(out))
	if line == "" {
		return "", fmt.Errorf("%s --version 没有输出", claudePath)
	}
	// 输出可能多行，取第一行（本机形态："2.1.91 (Claude Code)"）。
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	return line, nil
}

// parseVersion 解析 "2.1.91 (Claude Code)" 形态输出的版本号；失败报错。
func parseVersion(output string) ([3]int, error) {
	var out [3]int
	first := strings.Fields(output)
	if len(first) == 0 {
		return out, fmt.Errorf("版本输出为空: %q", output)
	}
	parts := strings.Split(first[0], ".")
	if len(parts) != 3 {
		return out, fmt.Errorf("版本不是三段式: %q", output)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, fmt.Errorf("版本段不是数字: %q", output)
		}
		out[i] = n
	}
	return out, nil
}

// versionAtLeast 报告 version 输出是否不低于 min（三段式逐段比较）。
func versionAtLeast(output, min string) bool {
	v, err := parseVersion(output)
	if err != nil {
		return false
	}
	m, err := parseVersion(min)
	if err != nil {
		return false
	}
	for i := range v {
		if v[i] != m[i] {
			return v[i] > m[i]
		}
	}
	return true
}

// checkVersionGate 是启动门禁：返回解析出的版本行；低于最低版本或解析
// 失败时返回带升级提示的错误。
func checkVersionGate(ctx context.Context, claudePath string) (string, error) {
	line, err := claudeVersion(ctx, claudePath)
	if err != nil {
		return "", err
	}
	if !versionAtLeast(line, MinClaudeVersion) {
		return "", fmt.Errorf(
			"claude 版本过低：%s < 最低要求 %s，请先升级（claude update）后再启动代理", line, MinClaudeVersion)
	}
	return line, nil
}
