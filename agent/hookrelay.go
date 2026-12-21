// 转发 hook（票 66，spec 决策 75 方案 A）：Claude Code 的命令型 hook 经
// 本机 hermes-agent 转发到 Hermes 的公共 hook 端点。判断顺序固定：
//  1. 环境里有远程助手给自家进程的标记 → 空回应退出（不联网、不落审计）；
//  2. cwd（hook 输入的 cwd，缺失用 CLAUDE_PROJECT_DIR）不在允许的文件夹里
//     → 空回应退出（不联网、不落审计）；
//     2b. 票 69：记录当前会话的收件箱索引（纯本机文件，不上报；session-end
//     删除）；随后探测运行锁——远程助手没在运行（锁没人持有）→ 不上报、
//     直接放行；判断不出照常转发；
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
	// hookDeliveredAction 是票 67 的送达审计动作：stop 的回应带顶层
	// decision=block，是“带指令的回应交给了 Claude Code 续做”的那一刻。
	hookDeliveredAction = "hook.instruction_delivered"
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
	// Audit 是转发进程本机审计的测试缝（票 67 审查修复）：非 nil 时替代
	// recordRelayAudit（送达审计经此写入，阻塞/出错由用例注入）；返回错误时
	// 只写 stderr 一行，退出码仍为 0。
	Audit func(cfg relayConfig, action, detail, reason string) error
	// InboxDir / LockDir 是票 69 的收件箱索引目录与运行锁目录。**留空 =
	// 关掉**（记录跳过、探测按"判断不出"）：缺省目录由生产入口
	// runHookRelayGuarded 填充（~/.hermes-agent/inbox、~/.hermes-agent/locks）
	// ——这样直接调 runHookRelay 的测试漏注入时按"没目录"安全降级，绝不
	// 触碰真实用户目录（票 69 审查修复 2）。
	InboxDir string
	LockDir  string
	// ProbeLock 是运行锁探测的测试缝（票 69）：非 nil 时以配置路径调用并
	// 采信结论（held = 在运行照常转发、free = 没在运行不上报、unknown =
	// 判断不出照常转发）；nil 用真探测（ProbeRunLock）。
	ProbeLock func(cfgPath string) LockState
	// flushStdout 由 runHookRelayGuarded 注入：把已缓冲的回应先交给真正的
	// stdout——审计排在回应写出之后，不能拖后给 Claude Code 的回应。
	flushStdout func()
}

// probeRelayRunLock 探测远程助手是否在运行（票 69）：探测缝优先（桩不触碰
// 文件系统）；没有缝时，配置路径为空（条目不该这样）或没注入运行锁目录
// （直接调 runHookRelay 的测试漏注入）按"判断不出"处理——照常转发，不触
// 碰真实目录（票 69 审查修复 2）。
func probeRelayRunLock(in relayInput, cfgPath string) LockState {
	if in.ProbeLock != nil {
		return in.ProbeLock(cfgPath)
	}
	if strings.TrimSpace(cfgPath) == "" || strings.TrimSpace(in.LockDir) == "" {
		return LockUnknown
	}
	return ProbeRunLock(cfgPath, in.LockDir)
}

// audit 写一条转发进程的本机审计（送达路径走测试缝与 stderr 提示；失败
// 只记 stderr，不影响退出码）。
func (in relayInput) audit(cfg relayConfig, action, detail, reason string) {
	write := in.Audit
	if write == nil {
		write = recordRelayAudit
	}
	if err := write(cfg, action, detail, reason); err != nil && in.Stderr != nil {
		fmt.Fprintf(in.Stderr, "hook：写审计失败（%s）：%v\n", action, err)
	}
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
		CWD       string `json:"cwd"`
		SessionID string `json:"session_id"`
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
	sessionID := strings.TrimSpace(fields.SessionID)

	cfg, err := hookRelayConfig(cfgPath)
	if err != nil {
		fmt.Fprintf(in.Stderr, "hook：%v\n", err)
		return 0
	}
	// 判断 2：cwd 不在允许的文件夹里（与代理、服务器同一把尺子）。
	if !agentserver.UnderWhitelist(cwd, cfg.Folders) {
		return 0
	}

	// 票 69：记录当前会话的收件箱索引（白名单判定之后、转发之前；不依赖
	// 运行锁——远程助手没在运行也写，纯本机文件，不上报，下次启动后还能
	// 用）。session-end 删除条目。地址与令牌只落这个文件，不进任何日志。
	recordInboxFromRelayEnv(in, spec, sessionID, cwd)

	// 票 69：探测运行锁——锁没人持有 = 远程助手没在运行 → 不上报、直接
	// 放行（Claude Code 不被拦住）。判断不出（目录不可用等）照常转发（现状）。
	if probeRelayRunLock(in, cfgPath) == LockFree {
		fmt.Fprintln(in.Stderr, "hook：远程助手未在运行，不上报")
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
	// 2xx 且回应体是 JSON 对象：原样写 stdout（字节不动）。票 67：stop 的
	// 回应顶层 decision=block 记一条 hook.instruction_delivered（插话经这
	// 台电脑交给 Claude Code 的那一刻）。顺序是先写 stdout 再记审计（审查
	// 修复）：这条 hook 在“电脑上的对话停下等你回话”的路径上，审计追加写
	// 慢不能拖后交给 Claude Code 的回应；guarded 路径先冲刷缓冲的回应，审
	// 计失败只写 stderr、不影响退出码。
	_, _ = in.Stdout.Write(respBody)
	if in.flushStdout != nil {
		in.flushStdout()
	}
	if spec.Event == "Stop" && topLevelDecision(respBody) == "block" {
		in.audit(cfg, hookDeliveredAction, spec.Key, "")
	}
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
	// 票 69：缺省目录只由生产入口填充（收件箱索引 + 运行锁）。直接调
	// runHookRelay 的测试漏注入时按"没目录"安全降级（记录跳过、探测判断
	// 不出），绝不触碰真实用户目录。
	if strings.TrimSpace(in.InboxDir) == "" {
		in.InboxDir = DefaultInboxDir()
	}
	if strings.TrimSpace(in.LockDir) == "" {
		in.LockDir = DefaultRunLockDir()
	}
	out := in.Stdout
	var buf bytes.Buffer
	in.Stdout = &buf
	// 票 67 审查修复：回应写完立即冲刷到真正的 stdout——后面的审计追加
	// 写再慢也不拖后回应；冲刷前 panic 仍一个字节都不写。
	in.flushStdout = func() {
		if out != nil {
			_, _ = out.Write(buf.Bytes())
		}
		buf.Reset()
	}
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

// topLevelDecision 取回应体顶层 decision 字段的字符串值（缺失或非串回空；
// 前置条件：isJSONObject 已通过）。
func topLevelDecision(raw []byte) string {
	var fields struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &fields); err != nil {
		return ""
	}
	return fields.Decision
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

// recordRelayAudit 追加一条转发进程的本机审计（票 66 的 hook.relay_failed
// 与票 67 的 hook.instruction_delivered 共用打开逻辑）：不含接入码、不含
// 请求体与回应体；路径解析同代理（security.audit_log 为空用缺省）。返回
// 打开/建目录失败的错误，由调用方决定怎么提示（失败不影响主路径）。
func recordRelayAudit(cfg relayConfig, action, detail, reason string) error {
	path := cfg.AuditLog
	if path == "" {
		path = DefaultAuditLogPath()
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("failed to create audit log dir: %w", err)
		}
	}
	audit, err := OpenAuditLog(path)
	if err != nil {
		return fmt.Errorf("failed to open audit log: %w", err)
	}
	defer audit.Close()
	audit.Record(AuditEntry{Action: action, Detail: detail, Reason: reason})
	return nil
}

// recordHookRelayFailure 追加一条 hook.relay_failed 审计（不含接入码、不含
// 请求体与回应体）。审计尽力而为，打开失败不影响放行（沿用票 66 口径）。
func recordHookRelayFailure(cfg relayConfig, eventKey, reason string) {
	_ = recordRelayAudit(cfg, hookRelayAction, eventKey, reason)
}
