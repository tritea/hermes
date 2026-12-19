// claudefake 是测试专用的假 claude（票 02 的 BDD 假依赖）：按参数与
// FAKE_CLAUDE_* 环境变量打印 canned 的 stream-json 事件、接受 stdin 行。
// 测试绝不调用真 claude（成本与不确定性）。行为对照 research 文档：
// 首条消息前不输出；每轮一条 init；回显用户消息（isReplay）；以 result
// 收轮；turn 进行中到达的消息并入同一轮（一条 result）。
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// config 是假 claude 的行为开关（全部来自环境变量，测试经 t.Setenv 注入）。
type config struct {
	version   string        // --version 的输出
	reply     string        // 每轮的 assistant 文本
	delay     time.Duration // assistant/result 相对 init 的延迟（steering 窗口）
	initDelay time.Duration // init 相对首条消息的延迟（spawning 窗口）
	tool      string        // 非空时先发一条 tool_use（该值为工具名）
	toolInput string        // tool_use 的 input JSON（默认 {"command":"echo hi"}）
	sessionID string        // 新会话的固定 sid（默认常量 UUID）
	crash     time.Duration // 非零时启动后延时退出 1（崩溃模拟）
	// permissions 非零时走 can_use_tool 握手（票 03）：tool_use 前发控制帧、
	// 从 stdin 等 control_response，按决策决定放行还是拒绝。
	permissions bool
	toolUseID   string // can_use_tool 的 tool_use_id（固定/可注入）
	requestID   string // control_request 的 request_id（与 tool_use_id 分离）
	// interruptMarker 非零时收到 interrupt 控制帧额外发一条 assistant
	// 事件（deny_interrupt 的代理行为断言用）。
	interruptMarker bool
	// interruptAbort 置位时复刻真 CLI 的打断语义（票 21，research 第 7 节）：
	// interrupt 打断进行中的轮——系统注入打断痕迹文本、result 改出
	// error_during_execution，进程保持存活等下一条消息。缺省（0）保持旧
	// 语义（interrupt 只回执、轮照常走完），deny_interrupt 用例不受影响。
	interruptAbort bool
	// permCrash 非零时在 can_use_tool 等待决策期间延时退出 1（模拟进程
	// 在权限等待中崩溃——FAKE_CLAUDE_CRASH_MS 的退出点在收输入之前，
	// 走不到握手）。
	permCrash time.Duration
	// streamText 非空时在终稿 assistant 之前发 stream_event 增量行（票 07）：
	// 一条 message_start（固定消息 id）加若干段 text_delta（逗号分隔），
	// 复刻 research 第 2 节实测的流式形态。
	streamText []string
	// streamStep 是相邻 text_delta 段的间隔（FAKE_CLAUDE_STREAM_STEP_MS）：
	// 非零时按它Sleep，让增量跨越代理的合帧窗口（定时冲刷路径的驱动器）。
	streamStep time.Duration
	// stdinLog 非空时把每个到达的 stdin 帧类别（type；control 帧带 subtype）
	// 按到达序追加进该文件（FAKE_CLAUDE_STDIN_LOG，票 39 的写入顺序断言用）。
	stdinLog string
	// replayHist 是 init 之后额外回显的历史用户消息（FAKE_CLAUDE_REPLAY_HIST，
	// 逗号分隔，票 20）：模拟“续开时回放历史用户消息”的 CLI 行为，供回填
	// 窗口的 replay 抑制断言（真实 2.1.91 实测 resume 不回放历史，见
	// session.go 的 WHY 注释）。
	replayHist []string
	// toolImage 非空时（FAKE_CLAUDE_TOOL_IMAGE=<path>）：权限 allow 后的
	// tool_result content 改成 image 块（plan §1(a) 实测形态）——票 54 的
	// 占位与取图用例靠它得到确定性的图片结果。
	toolImage string
	// longLineBytes 非零时（FAKE_CLAUDE_LONG_LINE_BYTES=<n>）：init 之后先
	// 输出一条约 n 字节的 user 文本事件（带 uuid）——子进程级的“超限行之
	// 后权限请求仍能读到”用例（票 54，测试把 stdout 单行上限缝调小）。
	longLineBytes int
	// argsLog 非空时（FAKE_CLAUDE_ARGS_LOG=<path>）启动时把收到的 argv 以
	// 空格连接追加一行（票 58：--model/--effort 参数与重启路径的断言用）。
	argsLog string
	// ignoreEOF 置位时（FAKE_CLAUDE_IGNORE_EOF=1）stdin EOF 后不退出，
	// 模拟“关 stdin 仍不收敛”的旧进程（票 58 的重启看门狗用例）。
	ignoreEOF bool
}

func envConfig() config {
	c := config{
		version:   "2.1.91 (Claude Code)",
		reply:     "PONG",
		toolInput: `{"command":"echo hi"}`,
		sessionID: "11111111-2222-4333-8444-555555555555",
		toolUseID: "call_fake_perm_1",
		requestID: "req_fake_perm_1",
	}
	if v := os.Getenv("FAKE_CLAUDE_VERSION"); v != "" {
		c.version = v
	}
	if v := os.Getenv("FAKE_CLAUDE_REPLY"); v != "" {
		c.reply = v
	}
	if v := os.Getenv("FAKE_CLAUDE_DELAY_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.delay = time.Duration(n) * time.Millisecond
		}
	}
	if v := os.Getenv("FAKE_CLAUDE_INIT_DELAY_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.initDelay = time.Duration(n) * time.Millisecond
		}
	}
	if v := os.Getenv("FAKE_CLAUDE_TOOL"); v != "" {
		c.tool = v
	}
	if v := os.Getenv("FAKE_CLAUDE_TOOL_INPUT"); v != "" {
		c.toolInput = v
	}
	if v := os.Getenv("FAKE_CLAUDE_SESSION_ID"); v != "" {
		c.sessionID = v
	}
	if v := os.Getenv("FAKE_CLAUDE_CRASH_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.crash = time.Duration(n) * time.Millisecond
		}
	}
	if v := os.Getenv("FAKE_CLAUDE_PERMISSIONS"); v != "" && v != "0" {
		c.permissions = true
	}
	if v := os.Getenv("FAKE_CLAUDE_TOOL_USE_ID"); v != "" {
		c.toolUseID = v
	}
	if v := os.Getenv("FAKE_CLAUDE_REQUEST_ID"); v != "" {
		c.requestID = v
	}
	if v := os.Getenv("FAKE_CLAUDE_INTERRUPT_MARKER"); v != "" && v != "0" {
		c.interruptMarker = true
	}
	if v := os.Getenv("FAKE_CLAUDE_INTERRUPT_ABORT"); v != "" && v != "0" {
		c.interruptAbort = true
	}
	if v := os.Getenv("FAKE_CLAUDE_PERM_CRASH_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			c.permCrash = time.Duration(n) * time.Millisecond
		}
	}
	if v := os.Getenv("FAKE_CLAUDE_STREAM_TEXT"); v != "" {
		for _, seg := range strings.Split(v, ",") {
			if seg != "" {
				c.streamText = append(c.streamText, seg)
			}
		}
	}
	if v := os.Getenv("FAKE_CLAUDE_STREAM_STEP_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.streamStep = time.Duration(n) * time.Millisecond
		}
	}
	if v := os.Getenv("FAKE_CLAUDE_REPLAY_HIST"); v != "" {
		for _, seg := range strings.Split(v, ",") {
			if seg != "" {
				c.replayHist = append(c.replayHist, seg)
			}
		}
	}
	if v := os.Getenv("FAKE_CLAUDE_UUID"); v != "" {
		lineUUID = v
	}
	if v := os.Getenv("FAKE_CLAUDE_STDIN_LOG"); v != "" {
		c.stdinLog = v
	}
	if v := os.Getenv("FAKE_CLAUDE_TOOL_IMAGE"); v != "" {
		c.toolImage = v
	}
	if v := os.Getenv("FAKE_CLAUDE_LONG_LINE_BYTES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.longLineBytes = n
		}
	}
	if v := os.Getenv("FAKE_CLAUDE_ARGS_LOG"); v != "" {
		c.argsLog = v
	}
	if v := os.Getenv("FAKE_CLAUDE_IGNORE_EOF"); v != "" && v != "0" {
		c.ignoreEOF = true
	}
	return c
}

// imageMediaTypeOf 按扩展名折媒体类型（png/jpg/jpeg/gif；其它原样透传）。
func imageMediaTypeOf(path string) string {
	switch {
	case strings.HasSuffix(strings.ToLower(path), ".png"):
		return "image/png"
	case strings.HasSuffix(strings.ToLower(path), ".jpg"), strings.HasSuffix(strings.ToLower(path), ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(strings.ToLower(path), ".gif"):
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}

// writeLongUserLine 输出一条约 n 字节的 user 文本事件（带 uuid）：键序按
// 真实 CLI 手拼（type 在前——行级 type 必须是行头里第一个 "type"，截断消
// 息的宽松扫描靠它），正文折成 text 块（截断消息才有可读的字面量）。
func writeLongUserLine(sid string, n int) {
	body := strings.Repeat("超", (n/3)+4)
	line := `{"type":"user","session_id":"` + sid + `","message":{"role":"user","content":[{"type":"text","text":"` + body + `"}]}}`
	for len(line) < n {
		line += " " // 填充到目标长度（JSON 语义不变）
	}
	writeLineRaw(line)
}

// logStdinFrame 把一行 stdin 帧的类别追加进 FAKE_CLAUDE_STDIN_LOG 文件（票
// 39 的写入顺序断言用）：记 type；control_request/control_response 带上各
// 自的 subtype，按到达序逐行落盘（scanner 循环串行调用）。
func logStdinFrame(path, line string) {
	var probe struct {
		Type    string `json:"type"`
		Request struct {
			Subtype string `json:"subtype"`
		} `json:"request"`
		Response struct {
			Subtype string `json:"subtype"`
		} `json:"response"`
	}
	_ = json.Unmarshal([]byte(line), &probe)
	kind := probe.Type
	switch probe.Type {
	case "control_request":
		kind = "control_request/" + probe.Request.Subtype
	case "control_response":
		kind = "control_response/" + probe.Response.Subtype
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	fmt.Fprintf(f, "%s\n", kind)
	_ = f.Close()
}

// sessionIDFromArgs 在 argv 里扫描 --session-id / --resume / --fork-session（与真 CLI
// 同名的参数决定 init 里的 session_id）。
//
// 票 23：argv 里出现 --strict-mcp-config / --mcp-config <path> / --settings
// <path> / --tools <list> / --disallowedTools <list> 时假 claude 原样忽略
// （上面的 switch 只认 --version/--resume/--session-id/--fork-session，新
// 旗标与其取值不匹配任何分支，不会崩溃）——真 CLI 的收窄行为由 research
// §12 实测钉住，假 claude 只需对新旗标保持沉默。
func sessionIDFromArgs(args []string, base string) string {
	hasResume, hasFork := false, false
	resumeValue := ""
	for i, a := range args {
		switch a {
		case "--fork-session":
			hasFork = true
		case "--resume":
			if i+1 < len(args) {
				resumeValue = args[i+1]
				hasResume = true
			}
		case "--session-id":
			if i+1 < len(args) {
				return args[i+1] // 预分配的 sid 原样使用
			}
		}
	}
	if hasResume {
		if hasFork {
			return newUUID() // 分叉：新 id（research 第 3 节）
		}
		if resumeValue != "" {
			return resumeValue // 原地续开：sid 不变
		}
	}
	return base
}

func main() {
	cfg := envConfig()
	args := os.Args[1:]
	for _, a := range args {
		if a == "--version" {
			fmt.Println(cfg.version)
			return
		}
	}
	// 票 23：环境转储模式（子进程环境净化的真子进程断言）——测试把
	// FAKE_CLAUDE_DUMP_ENV_FILE 指到临时文件，假 claude 启动时把收到的
	// 完整环境逐行写入，测试据此断言密钥类变量不可见、白名单变量可见。
	if dump := os.Getenv("FAKE_CLAUDE_DUMP_ENV_FILE"); dump != "" {
		_ = dumpEnv(dump)
	}
	// 票 58：argv 追加一行（重启路径断言“第二次 spawn 是 --resume … --model
	// X --effort Y”）。
	if cfg.argsLog != "" {
		if f, err := os.OpenFile(cfg.argsLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(f, "%s\n", strings.Join(args, " "))
			_ = f.Close()
		}
	}
	sid := sessionIDFromArgs(args, cfg.sessionID)

	if cfg.crash > 0 {
		time.Sleep(cfg.crash)
		os.Exit(1)
	}

	var mu sync.Mutex
	pending := []string{}
	inTurn := false
	// turnDone/turnActive 是挂起轮的收尾信号（票 39）：stdin EOF 时真 CLI 会
	// 把进行中的轮跑完、吐 result 再退出（research 第 7 节）——假 claude 此
	// 前直接退出会丢掉被打断轮的收尾事件，stop 路径的断言依赖这最后的
	// result。空闲进程无挂起轮，EOF 立即退出。
	turnDone := make(chan struct{})
	turnActive := false
	// permResponses 是 can_use_tool 决策的投递通道（按 request_id 关联）：
	// 主循环读 stdin 收 control_response，握手协程从这取决策。
	permResponses := map[string]chan map[string]any{}
	// interruptSeen 在收到 interrupt 控制帧时关闭：INTERRUPT_MARKER 模式下
	// 握手协程等它落完标记再出 result——标记因此稳定地先于 result 到达
	// （主循环与握手协程并发写 stdout，不排序的话标记可能晚于轮边界，
	// 测试快照会拿不到）。
	interruptSeen := make(chan struct{})
	// abortPending 是 INTERRUPT_ABORT 模式的打断标记（票 21）：interrupt 控
	// 制帧置位，待发的 result 改走“被打断的轮”（emitInterrupted）；新轮开
	// 始时复位——空闲期到达的迟到 interrupt 不能打断下一轮。
	abortPending := false

	// emitInit 出 init 与当下已排队消息的回显（阶段一）。票 20：历史回显
	// （FAKE_CLAUDE_REPLAY_HIST）紧跟 init、先于真实回显——模拟续开时回放
	// 历史用户消息的 CLI 行为。
	emitInit := func(sid string, texts []string) {
		writeLine(map[string]any{"type": "system", "subtype": "init", "session_id": sid})
		// 票 54：超限行用例——init 之后先输出一条超大 user 事件（带 uuid），
		// 测试把代理的 stdout 单行上限缝调小后，断言读取继续、后续的权限
		// 请求仍能转发、超限行的 uuid 仍被登记（不误判成本机窗口写入）。
		if cfg.longLineBytes > 0 {
			writeLongUserLine(sid, cfg.longLineBytes)
		}
		for _, h := range cfg.replayHist {
			writeLine(replayUser(h))
		}
		for _, t := range texts {
			writeLine(replayUser(t))
		}
	}
	// emitResult 出 tool_use/assistant/result（阶段二）：此刻前到达的消息
	// 已并入本轮（steering），只出一条 result。权限模式（票 03）：tool_use
	// 后走 can_use_tool 握手（research 第 4 节实测时序：assistant tool_use
	// 先出、控制帧随后）——发控制帧、等 control_response，allow 放行
	// 工具执行（tool_result 正常）、deny 拒绝该次调用（tool_result is_error
	// 带附言），claude 收到拒绝继续本轮（只挡这一次调用）。决策等待上限
	// 15 秒兜底（真 claude 会一直等，假 claude 不能把测试挂死）。
	emitResult := func(sid string, texts []string) {
		for _, t := range texts {
			writeLine(replayUser(t))
		}
		marker := cfg.reply
		if cfg.permissions && cfg.tool != "" {
			var input map[string]any
			_ = json.Unmarshal([]byte(cfg.toolInput), &input)
			writeLine(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{
				"role": "assistant", "content": []map[string]any{{"type": "tool_use", "name": cfg.tool, "input": input}},
			}})
			decision, ok := awaitPermission(cfg.requestID, cfg.tool, cfg.toolUseID, input, permResponses, &mu, cfg.permCrash)
			if !ok {
				decision = map[string]any{"behavior": "deny", "message": "审批超时"}
			}
			if decision["behavior"] == "allow" {
				if cfg.toolImage != "" {
					// 票 54：FAKE_CLAUDE_TOOL_IMAGE——allow 后的 tool_result
					// content 折成 image 块（plan §1(a) 的实测形态；base64
					// 逐字节取自文件，取图用例据此与记录文件对拍）。
					if raw, err := os.ReadFile(cfg.toolImage); err == nil {
						imageBlock := map[string]any{
							"type": "image",
							"source": map[string]any{
								"type":       "base64",
								"media_type": imageMediaTypeOf(cfg.toolImage),
								"data":       base64.StdEncoding.EncodeToString(raw),
							},
						}
						result := map[string]any{
							"type":        "tool_result",
							"tool_use_id": cfg.toolUseID,
							"content":     []map[string]any{imageBlock},
						}
						writeLine(map[string]any{
							"type": "user", "session_id": sid,
							"message": map[string]any{
								"role":    "user",
								"content": []map[string]any{result},
							},
						})
					} else {
						fmt.Fprintf(os.Stderr, "claudefake: tool image unreadable: %v\n", err)
					}
				} else {
					writeLine(map[string]any{"type": "user", "session_id": sid, "message": map[string]any{
						"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": cfg.toolUseID, "content": "ok"}},
					}})
				}
				marker = "PERM_ALLOWED"
			} else {
				msg, _ := decision["message"].(string)
				writeLine(map[string]any{"type": "user", "session_id": sid, "message": map[string]any{
					"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": cfg.toolUseID, "is_error": true, "content": msg}},
				}})
				marker = "PERM_DENIED"
				// deny_interrupt 的标记（INTERRUPT_RECEIVED）由主循环在扫到
				// interrupt 控制帧时写；这里等它落定再出 result——否则标记
				// 可能晚于轮边界，测试快照拿不到（真 claude 会在本轮内消化
				// 打断，事件先于 result）。
				if cfg.interruptMarker {
					select {
					case <-interruptSeen:
					case <-time.After(3 * time.Second):
					}
				}
			}
			// 权限握手期间到达的打断（deny_interrupt 等）：真 CLI 会中止本轮
			// 的正常收尾、改出被打断的轮——握手后复核一次（票 39 的
			// deny_interrupt 断言依赖；phase2 开头读的 aborted 在握手前）。
			mu.Lock()
			abortedLate := abortPending
			abortPending = false
			mu.Unlock()
			if abortedLate {
				emitInterruptedTail(sid, len(texts))
				return
			}
		}
		emitStreamEvents(sid, cfg.streamText, cfg.streamStep)
		writeLine(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{
			"role": "assistant", "content": []map[string]any{{"type": "text", "text": marker}},
		}})
		writeLine(map[string]any{
			"type": "result", "subtype": "success", "session_id": sid,
			"is_error": false, "num_turns": len(texts), "duration_ms": 100, "result": marker,
		})
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		// 票 39：到达序日志（FAKE_CLAUDE_STDIN_LOG）——“deny 回执先于
		// interrupt 写入 claude”的写入顺序断言依赖（deny_interrupt 等安全
		// 语义的顺序由代理代码结构保证，测试按到达序钉住）。scanner 循环
		// 是 stdin 的唯一读取方，落盘天然串行。
		if cfg.stdinLog != "" {
			logStdinFrame(cfg.stdinLog, line)
		}
		var probe struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &probe); err != nil {
			continue // 与真 CLI 一致：畸形行忽略
		}
		if probe.Type == "control_request" {
			// interrupt：回执 control_response（research 第 7 节）；
			// INTERRUPT_MARKER 时额外发一条 assistant 事件（deny_interrupt
			// 的代理行为断言用）并关 interruptSeen，让握手的 result 等标记
			// 落定。can_use_tool 不会从宿主侧发来（它是 CLI→宿主方向），
			// 按未知子型忽略。
			if interruptRequested(line) {
				if cfg.interruptMarker {
					writeLine(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{
						"role": "assistant", "content": []map[string]any{{"type": "text", "text": "INTERRUPT_RECEIVED"}},
					}})
				}
				if cfg.interruptAbort {
					mu.Lock()
					abortPending = true
					mu.Unlock()
				}
				select {
				case <-interruptSeen:
				default:
					close(interruptSeen)
				}
			}
			writeLine(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success",
			}})
			continue
		}
		if probe.Type == "control_response" {
			// can_use_tool 的决策回执：按 request_id 投递给等待中的握手协程；
			// 没人在等（interrupt/initialize 的回执）就忽略。
			if ch := takePermResponse(line, permResponses, &mu); ch != nil {
				ch <- decodeControlDecision(line)
			}
			continue
		}
		if probe.Type != "user" {
			continue
		}
		// user 消息：并入当前轮（steering 语义：进行中的轮只出一条 result）。
		mu.Lock()
		pending = append(pending, extractText(line))
		startTurn := !inTurn
		if startTurn {
			inTurn = true
			turnActive = true
			turnDone = make(chan struct{})
			// 迟到的 interrupt（空闲期到达）不带进新一轮。
			abortPending = false
		}
		done := turnDone
		mu.Unlock()
		if startTurn {
			// 阶段一：init 尽快出（默认 10ms；INIT_DELAY_MS 拉长 spawning 窗口），
			// 已到消息的回显随之；阶段二在 delay 之后出 assistant/result。
			initDelay := cfg.initDelay
			if initDelay <= 0 {
				initDelay = 10 * time.Millisecond
			}
			resultDelay := cfg.delay
			if resultDelay <= 0 {
				resultDelay = 10 * time.Millisecond
			}
			time.AfterFunc(initDelay, func() {
				// 阶段一出 init + 当下全部待发消息的回显，并清空队列；
				// 此后到阶段二之间到达的消息是 steering，随阶段二回显。
				mu.Lock()
				initial := append([]string(nil), pending...)
				pending = nil
				mu.Unlock()
				emitInit(sid, initial)
				time.AfterFunc(resultDelay, func() {
					mu.Lock()
					steered := append([]string(nil), pending...)
					pending = nil
					inTurn = false
					aborted := abortPending
					abortPending = false
					mu.Unlock()
					if aborted {
						emitInterrupted(sid, steered)
					} else {
						emitResult(sid, steered)
					}
					close(done)
					// turnActive 在事件写出、done 关闭之后才复位：EOF 若落在
					// 收尾窗口内，EOF 处理会等 done（而不是抢在事件写出前退
					// 出）——挂起轮的收尾事件不能丢（票 39）。
					mu.Lock()
					turnActive = false
					mu.Unlock()
				})
			})
		}
	}
	// stdin EOF：把进行中的轮跑完再退出（research 第 7 节，票 39）；空闲进
	// 程无挂起轮，立即退出。
	mu.Lock()
	active := turnActive
	eofDone := turnDone
	mu.Unlock()
	if active {
		select {
		case <-eofDone:
		case <-time.After(10 * time.Second):
		}
	}
	// 票 58：FAKE_CLAUDE_IGNORE_EOF——stdin 关闭后不退出（模拟迟迟不收敛的
	// 旧进程；重启路径必须靠看门狗 Kill 才能继续）。
	if cfg.ignoreEOF {
		for {
			time.Sleep(time.Hour)
		}
	}
	os.Exit(0)
}

// edeDiagnostic 是真 CLI 打断轮 result 的 errors 原文（2026-12-15 实测，
// 票 39 现象里的原始诊断串）。
var edeDiagnostic = "[ ede_diagnostic] result_type=user last_content_type=n/a stop_reason=null"

// emitInterrupted 出“被打断的轮”（票 21，research 第 7 节实测形态）：排队
// 消息照常回显，随后是系统注入的打断标记文本（无 isReplay），最后 result
// subtype=error_during_execution、is_error=true——claude 中断当前动作并
// 返回 result，进程保持存活等下一条消息（与真 CLI 的 Esc 同语义）。票 39：
// 标记正文与 errors 都对照真 CLI 的实测形态——代理匹配的是真 CLI，不是假
// claude 的历史形态。
func emitInterrupted(sid string, texts []string) {
	for _, t := range texts {
		writeLine(replayUser(t))
	}
	emitInterruptedTail(sid, len(texts))
}

// emitInterruptedTail 出被打断轮的收尾（打断标记 + ede 诊断 result）：
// emitInterrupted 与权限握手期间的打断（deny_interrupt）共用。numTurns 报
// 告本轮的实际消息数（真 CLI 的 num_turns 语义，不硬编码 0）。
func emitInterruptedTail(sid string, numTurns int) {
	writeLine(map[string]any{"type": "user", "session_id": sid, "message": map[string]any{
		"role":    "user",
		"content": []map[string]any{{"type": "text", "text": "[Request interrupted by user]"}},
	}})
	writeLine(map[string]any{
		"type": "result", "subtype": "error_during_execution", "session_id": sid,
		"is_error": true, "num_turns": numTurns, "duration_ms": 50, "result": nil,
		"errors": []string{edeDiagnostic},
	})
}

// fakeStreamMsgID 是 FAKE_CLAUDE_STREAM_TEXT 模式的固定流 id（message_start
// 的 message.id）：代理侧用“最近一次 message_start”归属增量，测试据此断言
// messages.delta 帧的 stream_id。
const fakeStreamMsgID = "msg_fake_stream_1"

// emitStreamEvents 按 FAKE_CLAUDE_STREAM_TEXT 发 stream_event 增量行
// （research 第 2 节的形态：message_start → 若干 content_block_delta/text_delta
// → 完整 assistant → result）。segments 为空时是普通模式，不发流事件。
func emitStreamEvents(sid string, segments []string, step time.Duration) {
	if len(segments) == 0 {
		return
	}
	writeLine(map[string]any{
		"type": "stream_event", "session_id": sid,
		"event": map[string]any{"type": "message_start", "message": map[string]any{"id": fakeStreamMsgID}},
	})
	for i, seg := range segments {
		if i > 0 && step > 0 {
			time.Sleep(step)
		}
		writeLine(map[string]any{
			"type": "stream_event", "session_id": sid,
			"event": map[string]any{"type": "content_block_delta", "index": 0,
				"delta": map[string]any{"type": "text_delta", "text": seg}},
		})
	}
}

// interruptRequested 报告一行 control_request 是否 interrupt 子型。
func interruptRequested(line string) bool {
	var req struct {
		Request struct {
			Subtype string `json:"subtype"`
		} `json:"request"`
	}
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return false
	}
	return req.Request.Subtype == "interrupt"
}

// takePermResponse 取走 request_id 对应的决策投递通道：有握手协程在等才
// 返回通道（interrupt/initialize 的回执没人在等，返回 nil 丢弃）。
func takePermResponse(line string, permResponses map[string]chan map[string]any, mu *sync.Mutex) chan map[string]any {
	var cr struct {
		Response struct {
			RequestID string `json:"request_id"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(line), &cr); err != nil {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	ch, ok := permResponses[cr.Response.RequestID]
	if !ok {
		return nil
	}
	delete(permResponses, cr.Response.RequestID)
	return ch
}

// decodeControlDecision 取 control_response 里的 decision 对象（allow 带
// updatedInput / deny 带 message）。
func decodeControlDecision(line string) map[string]any {
	var cr struct {
		Response struct {
			Response map[string]any `json:"response"`
		} `json:"response"`
	}
	if unmarshalErr := json.Unmarshal([]byte(line), &cr); unmarshalErr != nil {
		return map[string]any{}
	}
	if cr.Response.Response == nil {
		return map[string]any{}
	}
	return cr.Response.Response
}

// awaitPermission 跑 can_use_tool 握手（research 第 4 节实测时序）：先向
// stdout 发 control_request/can_use_tool，再登记投递通道、等 stdin 的
// control_response，超时按 deny“审批超时”收尾（真 claude 会一直等，假
// claude 不能把测试挂死——兜底语义恰好与服务器超时路径一致）。
func awaitPermission(requestID, toolName, toolUseID string, input map[string]any, permResponses map[string]chan map[string]any, mu *sync.Mutex, crashAfter time.Duration) (map[string]any, bool) {
	writeLine(map[string]any{
		"type":       "control_request",
		"request_id": requestID,
		"request": map[string]any{
			"subtype":     "can_use_tool",
			"tool_name":   toolName,
			"input":       input,
			"tool_use_id": toolUseID,
		},
	})
	ch := make(chan map[string]any, 1)
	mu.Lock()
	permResponses[requestID] = ch
	mu.Unlock()
	deadline := time.After(15 * time.Second)
	var crash <-chan time.Time
	if crashAfter > 0 {
		crash = time.After(crashAfter)
	}
	select {
	case decision := <-ch:
		return decision, true
	case <-crash:
		// 等待决策期间进程崩溃（os.Exit 顺带断开 stdout 管道）。
		os.Exit(1)
	case <-deadline:
		mu.Lock()
		delete(permResponses, requestID)
		mu.Unlock()
		return map[string]any{"behavior": "deny", "message": "审批超时"}, false
	}
	// 不可达：select 的三个分支都终止（crash 分支 os.Exit 编译器不认作
	// 终止语句，补一个兜底返回满足编译器）。
	return map[string]any{"behavior": "deny", "message": "审批超时"}, false
}

// extractText 从 stdin 的 user 行里取 text（回显用）。
func extractText(line string) string {
	var msg struct {
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err == nil {
		for _, b := range msg.Message.Content {
			if b.Text != "" {
				return b.Text
			}
		}
	}
	return ""
}

// replayUser 构造 --replay-user-messages 的回显事件（research 第 2 节）。
func replayUser(text string) map[string]any {
	return map[string]any{
		"type": "user", "isReplay": true,
		"message": map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": text}},
		},
	}
}

// lineUUID 是注入到每行输出的事件 uuid（FAKE_CLAUDE_UUID，票 33 的测试开
// 关）：真实 CLI 的 stream-json 公共字段带 uuid，且 transcript 行与 stdout
// 事件共用同一 uuid（research §2 + 2026-12-14 单轮实测）；票 33 的监视用例
// 靠它把“自己子进程的行”与“外部追加”区分开。
var lineUUID string

func writeLine(v map[string]any) {
	if lineUUID != "" {
		v["uuid"] = lineUUID
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	fmt.Println(string(raw))
}

// writeLineRaw 输出一条已序列化的行（不重排键序、可预置长度——票 54 的超
// 限行用例靠它写出足够大的 user 事件）。
func writeLineRaw(line string) {
	if lineUUID != "" && !strings.Contains(line, `"uuid":`) {
		// 在首个顶层键后插 uuid（宽松处理：超限行用例不需要严格键序）。
		if at := strings.Index(line, "{"); at >= 0 {
			line = line[:at+1] + `"uuid":"` + lineUUID + `",` + line[at+1:]
		}
	}
	fmt.Println(line)
}

// dumpEnv 把收到的完整环境逐行写入目标文件（票 23 的环境净化断言用）。
func dumpEnv(path string) error {
	return os.WriteFile(path, []byte(strings.Join(os.Environ(), "\n")), 0o600)
}

// newUUID 生成 v4 UUID（分叉续开的新会话 ID）。
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
