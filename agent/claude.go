// claude 子进程的托管（票 02、research 第 1/2/7 节）：按 stream-json 双向
// 流 spawn、stdin 写入、stdout 逐行解析、interrupt 控制帧与进程退出感知。
// 协议事实全部对照 research/cli-capabilities.md，不凭记忆编字段。
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// claudeStdinHeader 是每轮消息的 stdin 行形态（research 附录 A）：
// {"type":"user","message":{"role":"user","content":[{"type":"text","text":...}]}}。
type claudeStdinMessage struct {
	Type    string          `json:"type"`
	Message claudeStdinBody `json:"message"`
}

type claudeStdinBody struct {
	Role    string             `json:"role"`
	Content []claudeStdinBlock `json:"content"`
}

type claudeStdinBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// controlRequest 是 stdin 上的控制帧（research 第 4/7 节）：
// {"type":"control_request","request_id":...,"request":{"subtype":...}}。
type controlRequest struct {
	Type      string             `json:"type"`
	RequestID string             `json:"request_id"`
	Request   controlRequestBody `json:"request"`
}

type controlRequestBody struct {
	Subtype string `json:"subtype"`
}

// permissionAsk 是 can_use_tool 控制帧的载荷（research 第 4 节）：
// {"type":"control_request","request_id":...,"request":{"subtype":
// "can_use_tool","tool_name":...,"input":{...},"tool_use_id":...}}。
// Input 保留原样字节：allow 的 updatedInput 要原样回填。
type permissionAsk struct {
	RequestID string
	ToolName  string
	ToolUseID string
	Input     json.RawMessage
}

// claudeEvent 是 stdout 事件解析后的最小视图：只取代理需要的字段
// （research 第 2 节的事件清单），其余忽略。
type claudeEvent struct {
	// Type 是事件的 type 字段（system/assistant/user/result/...）。
	Type string
	// Subtype 是 system/result 事件的 subtype（init/success/...）。
	Subtype string
	// SessionID 是公共字段 session_id（system/assistant/user/result 都带）。
	SessionID string
	// Blocks 是 assistant/user 的 message.content 块。
	Blocks []claudeBlock
	// IsReplay 标记 stdin 用户消息的回显（--replay-user-messages）。
	IsReplay bool
	// Result 字段是 result 事件的最终文本（result 事件专有）。
	ResultText string
	// IsError/NumTurns/DurationMS/Errors 是 result 事件的元数据。
	IsError    bool
	NumTurns   int
	DurationMS int64
	Errors     []string
	// Permission 非 nil 时这是一条 can_use_tool 权限请求控制帧（票 03）：
	// 会话循环据此转发服务器并等待决策回执。
	Permission *permissionAsk
}

// claudeBlock 是 message.content 里的一个块（research 第 2 节）。
type claudeBlock struct {
	Kind      string         // text / tool_use / tool_result / thinking
	Text      string         // text 与 tool_result 的文本
	ToolName  string         // tool_use 的工具名
	ToolInput map[string]any // tool_use 的 input（只做摘要，不上传完整值）
	IsError   bool           // tool_result 的 is_error
}

// claudeStdoutLine 是 stdout 逐行 JSON 的原始形态（只声明用到的字段）。
type claudeStdoutLine struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	IsReplay  bool   `json:"isReplay"`
	// Request 是 stdout 控制帧的 request 体（--permission-prompt-tool stdio
	// 的 can_use_tool 走这里，research 第 4 节）；RequestID 是关联键。
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype   string          `json:"subtype"`
		ToolName  string          `json:"tool_name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
	} `json:"request"`
	// Message 是 assistant/user 的消息体。
	Message struct {
		Content []struct {
			Type    string          `json:"type"`
			Text    string          `json:"text"`
			Name    string          `json:"name"`
			Input   map[string]any  `json:"input"`
			IsError bool            `json:"is_error"`
			Content json.RawMessage `json:"content"` // tool_result 的字符串或块数组
		} `json:"content"`
	} `json:"message"`
	Result     json.RawMessage `json:"result"`
	IsError    bool            `json:"is_error"`
	NumTurns   int             `json:"num_turns"`
	DurationMS int64           `json:"duration_ms"`
	Errors     []string        `json:"errors"`
}

// parseClaudeLine 把 stdout 的一行 JSON 解析成代理视图；解析失败的行按
// 空事件处理（CLI 升级可能新增事件类型，代理不因未知行崩溃）。
func parseClaudeLine(line string) claudeEvent {
	var raw claudeStdoutLine
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return claudeEvent{}
	}
	ev := claudeEvent{
		Type:       raw.Type,
		Subtype:    raw.Subtype,
		SessionID:  raw.SessionID,
		IsReplay:   raw.IsReplay,
		IsError:    raw.IsError,
		NumTurns:   raw.NumTurns,
		DurationMS: raw.DurationMS,
		Errors:     raw.Errors,
	}
	// can_use_tool 控制帧（票 03）：折成代理内部的 permission_request 事件，
	// 由会话循环转发服务器；其余控制帧（interrupt 回执、control_response
	// 回显）保持原类型，走未知事件的忽略路径。
	if raw.Type == "control_request" && raw.Request.Subtype == "can_use_tool" {
		ev.Type = eventPermissionRequest
		ev.Permission = &permissionAsk{
			RequestID: raw.RequestID,
			ToolName:  raw.Request.ToolName,
			ToolUseID: raw.Request.ToolUseID,
			Input:     raw.Request.Input,
		}
		return ev
	}
	if len(raw.Result) > 0 && !strings.EqualFold(string(raw.Result), "null") {
		_ = json.Unmarshal(raw.Result, &ev.ResultText)
	}
	for _, b := range raw.Message.Content {
		block := claudeBlock{Kind: b.Type, Text: b.Text, ToolName: b.Name, ToolInput: b.Input, IsError: b.IsError}
		if b.Type == "tool_result" && b.Text == "" && len(b.Content) > 0 {
			block.Text = toolResultText(b.Content)
		}
		ev.Blocks = append(ev.Blocks, block)
	}
	return ev
}

// toolResultText 把 tool_result 的 content（字符串或块数组）摊平成文本。
func toolResultText(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil {
		parts := make([]string, 0, len(blocks))
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// claudeProcess 是一个托管中的 claude 子进程：一个进程一个会话
// （spec 3 决策 9）。Events 在进程退出后关闭；Wait 返回退出信号。
type claudeProcess struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	events  chan claudeEvent
	done    chan struct{}
	waitMu  sync.Mutex
	exitErr error
	writeMu sync.Mutex // stdin 的写串行化：会话循环与 interrupt 可能并发写
}

// eventPermissionRequest 是 can_use_tool 控制帧折算后的代理内部事件类型
// （不进 agentserver 的封闭词汇，也不进消息流）。
const eventPermissionRequest = "permission_request"

// baseClaudeArgs 是 spawn 的固定参数（research 附录 A 与第 4 节）：
// 权限模式固定 default（唯一把每个需审批调用交给代理的模式）；权限请求
// 以控制帧走 stdout（票 03）。服务器没有任何通道注入参数——bypassPermissions
// 在本机侧结构性排除（spec 3 决策 7）。
func baseClaudeArgs() []string {
	return []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--replay-user-messages",
		"--permission-mode", "default",
		"--permission-prompt-tool", "stdio",
	}
}

// spawnClaude 按 research 附录 A 的参数启动子进程：cwd 即工作目录；
// DISABLE_AUTOUPDATER 固定环境（长会话中途版本漂移会让协议失控）。
func spawnClaude(ctx context.Context, claudePath, dir string, extraArgs []string) (*claudeProcess, error) {
	args := baseClaudeArgs()
	args = append(args, extraArgs...)
	cmd := exec.CommandContext(ctx, claudePath, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "DISABLE_AUTOUPDATER=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create claude stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create claude stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start claude: %w", err)
	}
	p := &claudeProcess{
		cmd:    cmd,
		stdin:  stdin,
		events: make(chan claudeEvent, 64),
		done:   make(chan struct{}),
	}
	go p.readEvents(stdout)
	go p.awaitExit()
	return p, nil
}

// claudeArgs 组装启动参数：新会话用 --session-id 预分配（服务器以该 ID
// 作会话键）；续开用 --resume（分叉加 --fork-session，ADR-0014）。
func claudeArgs(kind string, sessionID string) []string {
	switch kind {
	case "start":
		return []string{"--session-id", sessionID}
	case "resume":
		return []string{"--resume", sessionID}
	case "fork":
		return []string{"--resume", sessionID, "--fork-session"}
	}
	return nil
}

// readEvents 逐行读 stdout 并解析；行事件进 Events。退出后关闭 Events。
// WHY 用大缓冲 Scanner：tool_result 的行可以非常大，默认 64KiB 会把
// 长结果行截断成两半，解析失败等于丢事件。
func (p *claudeProcess) readEvents(stdout io.Reader) {
	defer close(p.events)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		ev := parseClaudeLine(line)
		if ev.Type == "" {
			continue // 未知/畸形行：不进事件流（诊断靠日志，不在协议里）
		}
		select {
		case p.events <- ev:
		case <-p.done:
			return
		}
	}
	// 超长行（超过 16MiB 缓冲）或读错误会让 Scan 提前结束：不能静默截流，
	// 记一条 Warn 便于排障。事件流语义不变——Events 仍由 defer 关闭，
	// 会话循环按进程退出/收尾路径处理。
	if err := scanner.Err(); err != nil {
		slog.Default().Warn("claude stdout read stopped", "err", err)
	}
}

// awaitExit 等进程退出并记录退出错误；之后关闭 Events 的生产端。
func (p *claudeProcess) awaitExit() {
	err := p.cmd.Wait()
	p.waitMu.Lock()
	p.exitErr = err
	p.waitMu.Unlock()
	close(p.done)
}

// Events 返回事件流；进程退出后通道关闭（会话循环据此感知退出）。
func (p *claudeProcess) Events() <-chan claudeEvent { return p.events }

// Wait 返回进程退出信号通道。
func (p *claudeProcess) Wait() <-chan struct{} { return p.done }

// ExitError 返回进程退出错误（未退出时返回 nil）。
func (p *claudeProcess) ExitError() error {
	p.waitMu.Lock()
	defer p.waitMu.Unlock()
	return p.exitErr
}

// sendLine 往 stdin 写一行 JSON（串行化）。
func (p *claudeProcess) sendLine(line string) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if _, err := io.WriteString(p.stdin, line+"\n"); err != nil {
		return fmt.Errorf("failed to write claude stdin: %w", err)
	}
	return nil
}

// SendUserMessage 写入一条用户消息（research 第 1 节的 stdin 形态）。
func (p *claudeProcess) SendUserMessage(text string) error {
	msg := claudeStdinMessage{Type: "user", Message: claudeStdinBody{
		Role:    "user",
		Content: []claudeStdinBlock{{Type: "text", Text: text}},
	}}
	raw, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("failed to marshal user message: %w", err)
	}
	return p.sendLine(string(raw))
}

// permissionReply 是写回 claude 的一次权限决策（control_response 的
// response 体，research 第 4 节）：allow 必须带 updatedInput（对象，zod
// 校验——缺了工具调用直接失败），deny 必须带 message。
type permissionReply struct {
	Allow        bool
	Message      string
	UpdatedInput json.RawMessage
}

// RespondPermission 写 control_response（research 第 4 节实测时序）：
// {"type":"control_response","response":{"subtype":"success","request_id":
// ...,"response":{"behavior":"allow","updatedInput":...} | {"behavior":
// "deny","message":...}}}。allow 无回填时编 updatedInput 为空对象——
// 形态合规优先（zod 要求 record）。
func (p *claudeProcess) RespondPermission(requestID string, reply permissionReply) error {
	resp := map[string]any{}
	if reply.Allow {
		resp["behavior"] = "allow"
		if len(reply.UpdatedInput) > 0 {
			resp["updatedInput"] = json.RawMessage(reply.UpdatedInput)
		} else {
			resp["updatedInput"] = map[string]any{}
		}
	} else {
		resp["behavior"] = "deny"
		resp["message"] = reply.Message
	}
	line, err := json.Marshal(map[string]any{
		"type": "control_response",
		"response": map[string]any{
			"subtype":    "success",
			"request_id": requestID,
			"response":   resp,
		},
	})
	if err != nil {
		return fmt.Errorf("failed to marshal control_response: %w", err)
	}
	return p.sendLine(string(line))
}

// Interrupt 发 control_request interrupt（research 第 7 节）：打断当前轮，
// 进程仍存活可继续接消息。
func (p *claudeProcess) Interrupt() error {
	req := controlRequest{
		Type:      "control_request",
		RequestID: fmt.Sprintf("hermes-%d", time.Now().UnixNano()),
		Request:   controlRequestBody{Subtype: "interrupt"},
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("failed to marshal interrupt: %w", err)
	}
	return p.sendLine(string(raw))
}

// CloseStdin 关闭 stdin：当前轮跑完后进程退出（research 第 7 节）。
func (p *claudeProcess) CloseStdin() error { return p.stdin.Close() }

// Kill 强制终止进程（优雅关闭的兜底，Windows 上走 TerminateProcess）。
func (p *claudeProcess) Kill() error { return p.cmd.Process.Kill() }
