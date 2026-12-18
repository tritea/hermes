// claude 子进程的托管（票 02、research 第 1/2/7 节）：按 stream-json 双向
// 流 spawn、stdin 写入、stdout 逐行解析、interrupt 控制帧与进程退出感知。
// 协议事实全部对照 research/cli-capabilities.md，不凭记忆编字段。
package main

import (
	"bytes"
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
	// UUID 是公共字段 uuid（票 33）：自己子进程的事件行身份——transcript
	// 行与 stdout 事件共用同一 uuid（research §2 + 2026-12-14 单轮实测），
	// 监视器据此区分自己写的行与外部追加。
	UUID string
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
	// Raw 是 line_skipped 事件的超限行头（票 54）：截断消息从头部折出；
	// 正常事件不填（正文经 Blocks 视图）。
	Raw []byte
	// 以下为 stream_event 行折算的实时增量字段（票 07）。
	// StreamKind 是内嵌事件的 type（message_start/content_block_delta/...）。
	StreamKind string
	// StreamMsgID 是 message_start 的 message.id（解析层原样带出；“当前流
	// id”由 streamFolder 维护）。
	StreamMsgID string
	// DeltaType/DeltaText 是 content_block_delta 的 delta（text_delta 才上传）。
	DeltaType string
	DeltaText string
	// BlockIndex 是 content_block_delta 的 index（块归属键的一半）。
	BlockIndex int
	// StreamID 是折算后的流 id（当前 message_start 的消息 id；streamFolder
	// 维护，会话层据此合成 messages.delta 帧）。
	StreamID string
}

// claudeBlock 是 message.content 里的一个块（research 第 2 节）。票 54 起
// 图片块一并带出：Image 是顶层 image 块，Images 是 tool_result.content[]
// 里的嵌套图片块（文档顺序）；占位上传在 upload.go 折算。
type claudeBlock struct {
	Kind      string         // text / tool_use / tool_result / thinking / image
	Text      string         // text 与 tool_result 的文本
	ToolName  string         // tool_use 的工具名
	ToolInput map[string]any // tool_use 的 input（只做摘要，不上传完整值）
	IsError   bool           // tool_result 的 is_error
	Image     *imageBlock    // 顶层 image 块（票 54）
	Images    []imageBlock   // tool_result 的嵌套图片块（票 54，文档顺序）
}

// claudeStdoutLine 是 stdout 逐行 JSON 的原始形态（只声明用到的字段）。
type claudeStdoutLine struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	// UUID 是公共字段 uuid（票 33）：自己子进程的事件行身份（transcript 行
	// 与 stdout 事件同 uuid）。
	UUID     string `json:"uuid"`
	IsReplay bool   `json:"isReplay"`
	// Request 是 stdout 控制帧的 request 体（--permission-prompt-tool stdio
	// 的 can_use_tool 走这里，research 第 4 节）；RequestID 是关联键。
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype   string          `json:"subtype"`
		ToolName  string          `json:"tool_name"`
		Input     json.RawMessage `json:"input"`
		ToolUseID string          `json:"tool_use_id"`
	} `json:"request"`
	// Message 是 assistant/user 的消息体。块视图带 Source（票 54）：image
	// 块的 base64 source 以 RawMessage 承接（不二次复制 base64 字符串）。
	Message struct {
		Content []struct {
			Type    string          `json:"type"`
			Text    string          `json:"text"`
			Name    string          `json:"name"`
			Input   map[string]any  `json:"input"`
			IsError bool            `json:"is_error"`
			Content json.RawMessage `json:"content"` // tool_result 的字符串或块数组
			Source  json.RawMessage `json:"source"`  // image 块的 base64 source（票 54）
		} `json:"content"`
	} `json:"message"`
	// Event 是 stream_event 的内嵌事件体（--include-partial-messages，票 07）：
	// message_start 带 message.id；content_block_delta 带 index 与 delta。
	Event struct {
		Type  string `json:"type"`
		Index int    `json:"index"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
	} `json:"event"`
	Result     json.RawMessage `json:"result"`
	IsError    bool            `json:"is_error"`
	NumTurns   int             `json:"num_turns"`
	DurationMS int64           `json:"duration_ms"`
	Errors     []string        `json:"errors"`
}

// parseClaudeLine 把 stdout 的一行 JSON 解析成代理视图；解析失败的行按
// 空事件处理（CLI 升级可能新增事件类型，代理不因未知行崩溃）。入参持行
// 字节（票 54 审查：超长行可达 66MiB，string 转换是整行副本——json 直解
// []byte，全程不复制）。
func parseClaudeLine(line []byte) claudeEvent {
	var raw claudeStdoutLine
	if err := json.Unmarshal(line, &raw); err != nil {
		return claudeEvent{}
	}
	ev := claudeEvent{
		Type:       raw.Type,
		Subtype:    raw.Subtype,
		SessionID:  raw.SessionID,
		UUID:       raw.UUID,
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
	// stream_event 行（票 07）：折成增量视图字段（不在此处决定上传与否——
	// 只取 text_delta 的判定在 streamFolder，那里还维护“当前流 id”）。
	if raw.Type == "stream_event" {
		ev.StreamKind = raw.Event.Type
		ev.StreamMsgID = raw.Event.Message.ID
		ev.BlockIndex = raw.Event.Index
		ev.DeltaType = raw.Event.Delta.Type
		ev.DeltaText = raw.Event.Delta.Text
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
		// 票 54：图片块按同一枚举规则带出（顶层 image / tool_result 嵌套）；
		// 占位的折算在 upload.go。
		if b.Type == "image" && len(b.Source) > 0 {
			var src imageSource
			if err := json.Unmarshal(b.Source, &src); err == nil {
				// 只认 base64 source（与枚举口径一致，审查发现）。
				if img, ok := imageBlockOfSource(&src); ok {
					block.Image = &img
				}
			}
		}
		if b.Type == "tool_result" && len(b.Content) > 0 {
			if imgs, ok := contentImages(b.Content); ok {
				block.Images = imgs
			}
		}
		ev.Blocks = append(ev.Blocks, block)
	}
	return ev
}

// eventStreamDelta 是 stream_event 折算后的代理内部事件类型（票 07，不进
// agentserver 的封闭词汇，也不进消息流——归一化上传与增量帧分开走）。
const eventStreamDelta = "stream_delta"

// streamFolder 把 stream_event 行折成上传事件（票 07）：只转发
// content_block_delta 的 text_delta——thinking_delta 是内部推理、
// input_json_delta 是工具参数增量，终稿由 messages.append 权威落库，增量
// 对 web 渲染没有意义；其余流事件（start/stop/message_delta）同理。
// 状态是“最近一次 message_start 的消息 id”：增量行自身不带可归属的消息
// id，用它补齐（拿不到给空串——协议上 message_start 先行，缺失只在畸形
// 流里发生）；result 是轮边界，清空状态，旧轮的流 id 不带进新轮。
// 保持纯函数可测：状态在 folder 上，readEvents 逐行喂。
type streamFolder struct {
	currentMsgID string
}

// fold 折算一条解析事件：返回折算结果与是否进入事件流。
func (f *streamFolder) fold(ev claudeEvent) (claudeEvent, bool) {
	if ev.Type == "result" {
		// 轮边界：清空“当前流 id”（票 07 契约的累积状态清理点）；result
		// 本身照常放行——它是状态机推进与批量放行的驱动事件，不能丢。
		f.currentMsgID = ""
		return ev, true
	}
	if ev.Type != "stream_event" {
		return ev, true
	}
	switch ev.StreamKind {
	case "message_start":
		if ev.StreamMsgID != "" {
			f.currentMsgID = ev.StreamMsgID
		}
		return claudeEvent{}, false
	case "content_block_delta":
		if ev.DeltaType != "text_delta" || ev.DeltaText == "" {
			return claudeEvent{}, false
		}
		out := ev
		out.Type = eventStreamDelta
		out.StreamID = f.currentMsgID
		return out, true
	default:
		return claudeEvent{}, false
	}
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
	// cleanup 是进程退出后的清理回调（票 23）：临时安全文件目录随进程
	// 消亡——Windows argv 转义优先用文件传 JSON，退出即删，不留盘上残留。
	cleanup func()
	// readerDone 在读协程退出（EOF/读错误/放弃投递）时关闭（票 42）：退出
	// 路径先等它再 cmd.Wait，避免 Wait 关闭管道读端时还有未读数据。
	readerDone chan struct{}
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
		// WHY include-partial-messages：没有它 stdout 不出现 stream_event 行
		// （research 第 2 节），web 端的实时流式退化为“等终稿”（票 07）。
		"--include-partial-messages",
	}
}

// claudeSpawnConfig 是 spawn 的附加项（票 23）：env 是子进程完整环境
// （已按 env_allow 白名单净化）；cleanup 在进程退出后执行（临时安全文件
// 清理）。零值 = 旧行为（os.Environ() 全量继承）。
type claudeSpawnConfig struct {
	env     []string
	cleanup func()
}

// ClaudeSpawnOption 定制一次 spawn（票 23）。
type ClaudeSpawnOption func(*claudeSpawnConfig)

// WithEnv 覆盖子进程环境（票 23：按 env_allow 白名单净化的环境）。
func WithEnv(env []string) ClaudeSpawnOption {
	return func(c *claudeSpawnConfig) { c.env = env }
}

// WithCleanup 注册进程退出后的清理回调（票 23：临时安全文件目录）。
func WithCleanup(fn func()) ClaudeSpawnOption {
	return func(c *claudeSpawnConfig) { c.cleanup = fn }
}

// spawnClaude 按 research 附录 A 的参数启动子进程：cwd 即工作目录；
// options 可覆盖环境与注册退出清理（票 23）。缺省环境 = os.Environ() +
// DISABLE_AUTOUPDATER（旧行为，直接调用的测试不受影响）。
func spawnClaude(ctx context.Context, claudePath, dir string, extraArgs []string, opts ...ClaudeSpawnOption) (*claudeProcess, error) {
	var oc claudeSpawnConfig
	for _, opt := range opts {
		opt(&oc)
	}
	args := baseClaudeArgs()
	args = append(args, extraArgs...)
	cmd := exec.CommandContext(ctx, claudePath, args...)
	cmd.Dir = dir
	if oc.env != nil {
		cmd.Env = oc.env
	} else {
		cmd.Env = append(os.Environ(), "DISABLE_AUTOUPDATER=1")
	}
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
		cmd:        cmd,
		stdin:      stdin,
		events:     make(chan claudeEvent, 64),
		done:       make(chan struct{}),
		readerDone: make(chan struct{}),
		cleanup:    oc.cleanup,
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

// liveMaxLineBytes 是 stdout 单行的读取上限（票 54 的测试缝）：生产取
// maxTranscriptLineBytes（72MiB，装得下一张上限原图的单行）；超限行折成
// line_skipped 事件（uuid 从丢弃流里扫描登记），读取继续——旧的 Scanner
// 一超即停摆，一行大图会让之后的事件全部丢失。
var liveMaxLineBytes = maxTranscriptLineBytes

// eventLineSkipped 是“超限行被跳过”的代理内部事件类型（票 54，不进
// agentserver 的封闭词汇；会话层据它登记行身份并折一条截断消息）。
const eventLineSkipped = "line_skipped"

// readEvents 逐行读 stdout 并解析；行事件进 Events。退出后关闭 Events。
// WHY lineReader 而不是 Scanner（票 54）：Scanner 超限即停——一张大图之后
// 的权限请求、result 全部读不到。超限行折成 line_skipped（带扫描出的
// uuid），后续行照常。
func (p *claudeProcess) readEvents(stdout io.Reader) {
	p.readEventsFrom(stdout, liveMaxLineBytes)
}

// readEventsFrom 是 readEvents 的可注入形态（上限作参数，测试收窄跑超限
// 用例）。
func (p *claudeProcess) readEventsFrom(stdout io.Reader, maxLineBytes int) {
	defer close(p.events)
	defer func() {
		if p.readerDone != nil {
			close(p.readerDone)
		}
	}()
	lr := newLineReader(stdout, maxLineBytes)
	// “当前流 id”是 readEvents 的行间状态（票 07）：放在这里而不是解析
	// 函数里，保持 parseClaudeLine 与 streamFolder 都是纯函数可测。
	folder := &streamFolder{}
	for {
		line, info, err := lr.Next()
		if err != nil {
			if err != io.EOF {
				// 读错误不能静默截流：记一条 Warn 便于排障。事件流语义不变
				// ——Events 仍由 defer 关闭，会话循环按进程退出/收尾路径处理。
				slog.Default().Warn("claude stdout read stopped", "err", err)
			}
			return
		}
		if info.TooLong {
			// 超限行（票 54）：折成 line_skipped 事件——uuid 从丢弃流里扫
			// 出（行头里没有它），会话层据此登记身份并上传一条截断消息；
			// 后面的行照常读。Raw 是保留的行头（截断消息的材料）。
			slog.Default().Warn("claude stdout line over limit, skipped", "bytes", len(line), "uuid", info.UUID)
			folded, emit := folder.fold(claudeEvent{
				Type: eventLineSkipped,
				UUID: info.UUID,
				Raw:  line,
			})
			p.deliver(folded, emit)
			continue
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		ev := parseClaudeLine(line)
		if ev.Type == "" {
			continue // 未知/畸形行：不进事件流（诊断靠日志，不在协议里）
		}
		folded, emit := folder.fold(ev)
		p.deliver(folded, emit)
	}
}

// deliver 折算后投递一条事件（票 42 Fix A 的投递语义原样保留）。
func (p *claudeProcess) deliver(folded claudeEvent, emit bool) {
	if !emit || folded.Type == "" {
		return // 折算后不上传的流事件
	}
	// 先做一次非阻塞投递——done 关闭后缓冲仍可能有空位，旧实现里 select
	// 两分支同就绪、每轮 50% 概率放弃这条行（它的 uuid 就永远不注册）。
	// 缓冲满时才退到带 done 的阻塞等待；票 41 的排空保证退出后仍有消费者
	// 至少 2 秒。
	select {
	case p.events <- folded:
		return
	default:
	}
	select {
	case p.events <- folded:
	case <-p.done:
	}
}

// awaitExit 等进程退出并记录退出错误；之后关闭 Events 的生产端，并执行
// 注册的清理回调（票 23：临时安全文件目录随进程消亡）。
// exitReadGrace 是退出路径等待读协程读完的上限（票 42 Fix B）：子进程派生
// 的后台进程可能占着 stdout 写端让 EOF 迟迟不来，不能被它拖死关闭流程。
const exitReadGrace = 2 * time.Second

func (p *claudeProcess) awaitExit() {
	// 票 42 Fix B：os/exec 文档明确“读没读完就 Wait 是不正确的”——Wait 会
	// 关闭 stdout 管道的读端，未读走的尾部行随之丢失。先等读协程读到 EOF
	// （子进程退出即关闭写端，与是否 Wait 无关）再 Wait 回收进程；读协程
	// 超时未结束时照旧 Wait（它会因读端关闭而结束）。
	if p.readerDone != nil {
		select {
		case <-p.readerDone:
		case <-time.After(exitReadGrace):
		}
	}
	err := p.cmd.Wait()
	p.waitMu.Lock()
	p.exitErr = err
	cleanup := p.cleanup
	p.waitMu.Unlock()
	close(p.done)
	if cleanup != nil {
		cleanup()
	}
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
