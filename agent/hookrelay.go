// 转发 hook（票 66，spec 决策 75 方案 A）：Claude Code 的命令型 hook 经
// 本机 hermes-agent 转发到 Hermes 的公共 hook 端点。三道判断顺序固定：
//  1. 环境里有远程助手给自家进程的标记 → 空回应退出（不联网、不落审计）；
//  2. cwd（hook 输入的 cwd，缺失用 CLAUDE_PROJECT_DIR）不在允许的文件夹里
//     → 空回应退出（不联网、不落审计）；
//  3. 其余 → POST 到 Hermes，回应体是 JSON 对象则原样写 stdout；失败放行
//     （stdout 空）、stderr 一行、审计 hook.relay_failed。
//
// 退出码恒为 0：没有 Git Bash 的 Windows 上，命令型 PermissionRequest hook
// 退出码不是 0/2 会被 Claude Code 当成失败并拦住这次调用（research §13.10）。
// stdout 只写 Hermes 的回应 JSON 对象，其余信息一律写 stderr。
// 转发不依赖运行中的代理：只读 agent.yaml 直接调 Hermes 公共 API（ADR-0001）。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// hookSessionEnv 是代理固定注入自家 claude 子进程的环境标记（票 66）：转发
// hook 第一道判断据此跳过，远程助手自己起的对话不再上报 hook。
const hookSessionEnv = "HERMES_AGENT_SESSION"

const (
	hookStdinLimit    = 1 << 20 // hook 输入上限（超过按范围外处理）
	hookResponseLimit = 1 << 20 // 回应体读取上限
	hookRelayAction   = "hook.relay_failed"
)

// hookEventSpec 是一个核心 hook 事件的固定契约（§0 第 3 条与 §1.1）。
type hookEventSpec struct {
	Event        string        // Claude Code 事件名（设置文件的键）
	Key          string        // 子命令参数与 /api/v1/hooks/{event} 路径段
	EntryTimeout int           // 设置文件条目里的 timeout 秒数；0 = 不写
	RelayTimeout time.Duration // 转发进程的 HTTP 超时（比条目略小）
}

// hookEvents 是有序的四个核心事件（只转发这四个；StopFailure/Notification 不加）。
var hookEvents = []hookEventSpec{
	{"UserPromptSubmit", "user-prompt-submit", 0, 28 * time.Second},
	{"PermissionRequest", "permission-request", 660, 650 * time.Second},
	{"Stop", "stop", 660, 650 * time.Second},
	{"SessionEnd", "session-end", 5, 4 * time.Second},
}

// hookEventByKey 按子命令参数/路径段查事件。
func hookEventByKey(key string) (hookEventSpec, bool) {
	for _, spec := range hookEvents {
		if spec.Key == key {
			return spec, true
		}
	}
	return hookEventSpec{}, false
}

// relayInput 是转发 hook 的全部依赖（测试注入，不碰 os.Stdin/Stdout）。
type relayInput struct {
	Args   []string // 子命令参数（不含程序名；含 --config 与 hook <event>）
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	Exe    string // 当前可执行文件路径（预留；测试可注入）
	// 测试缝：Timeout 非零时覆盖该事件的 HTTP 超时；Client 非 nil 时替代默认
	// 钉扎客户端。
	Timeout time.Duration
	Client  *http.Client
}

// relayConfig 是转发 hook 从 agent.yaml 读到的配置子集（§1.4 第 4 步）。
type relayConfig struct {
	Server      string
	Folders     []string
	Fingerprint string
	AuditLog    string
	Token       string
}

// hookRelayConfig 读转发 hook 的配置：loadRelayConfig（只要求 server）+
// hooks 用途的接入码（agent.yaml 的 hooks.token → hooks.token_file/缺省文件）。
func hookRelayConfig(path string) (relayConfig, error) {
	if strings.TrimSpace(path) == "" {
		return relayConfig{}, errors.New("缺少配置文件路径（--config）")
	}
	cfg, err := loadRelayConfig(path)
	if err != nil {
		return relayConfig{}, err
	}
	token, _ := loadHooksToken(cfg)
	return relayConfig{
		Server:      cfg.Server,
		Folders:     cfg.Folders,
		Fingerprint: cfg.Security.ServerFingerprint,
		AuditLog:    cfg.Security.AuditLog,
		Token:       token,
	}, nil
}

// runHookRelay 是 `hermes-agent --config <cfg> hook <event>` 的入口：返回
// 进程退出码，恒为 0（参数不合法、配置缺失、转发失败都退 0，错误写 stderr）。
func runHookRelay(in relayInput) int {
	if in.Stdout == nil {
		in.Stdout = io.Discard
	}
	if in.Stderr == nil {
		in.Stderr = io.Discard
	}
	if in.Getenv == nil {
		in.Getenv = os.Getenv
	}

	cfgPath, eventKey, ok := parseHookRelayArgs(in.Args)
	if !ok {
		fmt.Fprintln(in.Stderr, "hook：参数不合法，用法：hermes-agent --config <cfg> hook <event>")
		return 0
	}
	spec, ok := hookEventByKey(eventKey)
	if !ok {
		fmt.Fprintf(in.Stderr, "hook：未知事件 %q\n", eventKey)
		return 0
	}

	// 判断 1：远程助手自己起的进程（不读 stdin/配置，不联网，不落审计）。
	if in.Getenv(hookSessionEnv) != "" {
		return 0
	}

	body, err := io.ReadAll(io.LimitReader(in.Stdin, hookStdinLimit+1))
	if err != nil || len(bytes.TrimSpace(body)) == 0 {
		return 0
	}
	if len(body) > hookStdinLimit {
		return 0 // 超过上限按范围外处理
	}
	var fields struct {
		CWD string `json:"cwd"`
	}
	if err := json.Unmarshal(body, &fields); err != nil {
		return 0 // 坏 JSON 按范围外处理
	}
	cwd := strings.TrimSpace(fields.CWD)
	if cwd == "" {
		cwd = strings.TrimSpace(in.Getenv("CLAUDE_PROJECT_DIR"))
	}
	if cwd == "" {
		return 0
	}

	cfg, err := hookRelayConfig(cfgPath)
	if err != nil {
		fmt.Fprintf(in.Stderr, "hook：%v\n", err)
		return 0
	}
	// 判断 2：cwd 不在允许的文件夹里（与代理、服务器同一把尺子）。
	if !agentserver.UnderWhitelist(cwd, cfg.Folders) {
		return 0
	}
	// 判断 3：转发。没有接入码就不发请求（否则每次都失败）。
	if cfg.Token == "" {
		fmt.Fprintln(in.Stderr, "hook：未配置 hooks 接入码（agent.yaml 的 hooks.token 或 hooks_token 文件）")
		return 0
	}

	base, err := hookBaseURL(cfg.Server)
	if err != nil {
		fmt.Fprintf(in.Stderr, "hook：%v\n", err)
		recordHookRelayFailure(cfg, spec.Key, "unreachable")
		return 0
	}
	endpoint := base + "/" + spec.Key

	timeout := spec.RelayTimeout
	if in.Timeout > 0 {
		timeout = in.Timeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		fmt.Fprintf(in.Stderr, "hook：构造请求失败：%v\n", err)
		recordHookRelayFailure(cfg, spec.Key, "unreachable")
		return 0
	}
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "hermes-agent/"+agentVersion)

	client := in.Client
	if client == nil {
		client = relayHTTPClient(cfg.Server, cfg.Fingerprint)
	} else {
		cp := *client
		cp.CheckRedirect = noRedirect
		client = &cp
	}
	resp, err := client.Do(req)
	if err != nil {
		reason := "unreachable"
		if isTimeoutErr(err) {
			reason = "timeout"
		}
		fmt.Fprintf(in.Stderr, "hook：转发失败（%s）：%v\n", reason, err)
		recordHookRelayFailure(cfg, spec.Key, reason)
		return 0
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, hookResponseLimit+1))
	if err != nil {
		reason := "bad_response"
		if isTimeoutErr(err) {
			reason = "timeout"
		}
		fmt.Fprintf(in.Stderr, "hook：读取回应失败（%s）：%v\n", reason, err)
		recordHookRelayFailure(cfg, spec.Key, reason)
		return 0
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		reason := fmt.Sprintf("status_%d", resp.StatusCode)
		fmt.Fprintf(in.Stderr, "hook：Hermes 回应状态 %d\n", resp.StatusCode)
		recordHookRelayFailure(cfg, spec.Key, reason)
		return 0
	}
	if len(respBody) > hookResponseLimit || !isJSONObject(respBody) {
		fmt.Fprintln(in.Stderr, "hook：Hermes 回应不是 JSON 对象")
		recordHookRelayFailure(cfg, spec.Key, "bad_response")
		return 0
	}
	// 2xx 且回应体是 JSON 对象：原样写 stdout（字节不动）。
	_, _ = in.Stdout.Write(respBody)
	return 0
}

// parseHookRelayArgs 解析 hook 子命令参数：--config <cfg> 之后是 hook <event>。
func parseHookRelayArgs(args []string) (configPath, eventKey string, ok bool) {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfg := fs.String("config", "", "")
	if err := fs.Parse(args); err != nil {
		return "", "", false
	}
	rest := fs.Args()
	if len(rest) < 2 || rest[0] != "hook" {
		return "", "", false
	}
	return *cfg, rest[1], true
}

// hookBaseURL 把 agent.yaml 的 server 归一成转发端点前缀（不含事件段）：
// ws→http、wss→https，保留路径前缀；明文 http:// 只允许本机回环地址（与
// validateServerTransport 同一把尺子）。
func hookBaseURL(server string) (string, error) {
	raw := strings.TrimSpace(server)
	if raw == "" {
		return "", errors.New("服务器地址为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid server url %q: %w", server, err)
	}
	if u.Host == "" {
		return "", fmt.Errorf("invalid server url %q: missing host", server)
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "https"
	case "http", "ws":
		u.Scheme = "http"
	default:
		return "", fmt.Errorf("unsupported scheme %q in %q", u.Scheme, server)
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return "", fmt.Errorf("明文 http:// 仅允许本机回环地址；远程地址 %s 必须使用 https://", u.Hostname())
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/api/v1/hooks"
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// noRedirect 禁止 HTTP 客户端跟随重定向（票 66 审查项 4）：同主机的
// https→http 重定向会把 Authorization 里的接入码以明文带出去；3xx 作为
// 失败处理（不写 stdout、落审计）。
func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// relayHTTPClient 是转发 hook 的 HTTP 客户端：复用代理的钉扎客户端（指纹
// 非空时校验叶子证书），不走系统代理（pinnedHTTPTransport 的 Transport 无
// Proxy），且不跟随重定向。server 参数保留给与 hookBaseURL 对称的调用面。
func relayHTTPClient(_ string, fingerprint string) *http.Client {
	c := pinnedHTTPTransport(fingerprint)
	c.CheckRedirect = noRedirect
	return c
}

// runHookRelayGuarded 是 main 里 hook 子命令分支的入口（票 66 审查项 3）：
// Go panic 的退出码是 2，而没装 Git Bash 的 Windows 上 Claude Code 会把
// PermissionRequest hook 的退出码 2 当成拦截。panic 时写 stderr 一行、不写
// stdout、退出码仍为 0；stdout 先缓冲，panic 路径保证一个字节都不写出。
func runHookRelayGuarded(in relayInput) (code int) {
	out := in.Stdout
	var buf bytes.Buffer
	in.Stdout = &buf
	defer func() {
		if r := recover(); r != nil {
			if in.Stderr != nil {
				fmt.Fprintf(in.Stderr, "hook：内部错误：%v\n", r)
			}
			code = 0
			return
		}
		if out != nil {
			_, _ = out.Write(buf.Bytes())
		}
	}()
	return runHookRelay(in)
}

// isJSONObject 报告回应体是否是一个合法 JSON 对象（含 {}），且无尾随内容。
func isJSONObject(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return false
	}
	var extra any
	return dec.Decode(&extra) == io.EOF
}

// isTimeoutErr 报告 HTTP 错误是否属于超时（上下文截止或网络超时）。
func isTimeoutErr(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return os.IsTimeout(err)
}

// recordHookRelayFailure 追加一条 hook.relay_failed 审计（不含接入码、不含
// 请求体与回应体；路径解析同代理：security.audit_log 为空用缺省）。审计
// 尽力而为，打开失败不影响放行。
func recordHookRelayFailure(cfg relayConfig, eventKey, reason string) {
	path := cfg.AuditLog
	if path == "" {
		path = DefaultAuditLogPath()
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return
		}
	}
	audit, err := OpenAuditLog(path)
	if err != nil {
		return
	}
	defer audit.Close()
	audit.Record(AuditEntry{Action: hookRelayAction, Detail: eventKey, Reason: reason})
}
