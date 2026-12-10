// claudefake 是测试专用的假 claude（票 02 的 BDD 假依赖）：按参数与
// FAKE_CLAUDE_* 环境变量打印 canned 的 stream-json 事件、接受 stdin 行。
// 测试绝不调用真 claude（成本与不确定性）。行为对照 research 文档：
// 首条消息前不输出；每轮一条 init；回显用户消息（isReplay）；以 result
// 收轮；turn 进行中到达的消息并入同一轮（一条 result）。
package main

import (
	"bufio"
	"crypto/rand"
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
}

func envConfig() config {
	c := config{
		version:   "2.1.91 (Claude Code)",
		reply:     "PONG",
		toolInput: `{"command":"echo hi"}`,
		sessionID: "11111111-2222-4333-8444-555555555555",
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
	return c
}

// main 的 argv 里扫描 --session-id / --resume / --fork-session（与真 CLI
// 同名的参数决定 init 里的 session_id）。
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
	sid := sessionIDFromArgs(args, cfg.sessionID)

	if cfg.crash > 0 {
		time.Sleep(cfg.crash)
		os.Exit(1)
	}

	var mu sync.Mutex
	pending := []string{}
	var turn *time.Timer
	inTurn := false

	// emitInit 出 init 与当下已排队消息的回显（阶段一）。
	emitInit := func(sid string, texts []string) {
		writeLine(map[string]any{"type": "system", "subtype": "init", "session_id": sid})
		for _, t := range texts {
			writeLine(replayUser(t))
		}
	}
	// emitResult 出 tool_use/assistant/result（阶段二）：此刻前到达的消息
	// 已并入本轮（steering），只出一条 result。
	emitResult := func(sid string, texts []string) {
		for _, t := range texts {
			writeLine(replayUser(t))
		}
		if cfg.tool != "" {
			var input map[string]any
			_ = json.Unmarshal([]byte(cfg.toolInput), &input)
			writeLine(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{
				"role": "assistant", "content": []map[string]any{{"type": "tool_use", "name": cfg.tool, "input": input}},
			}})
		}
		writeLine(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{
			"role": "assistant", "content": []map[string]any{{"type": "text", "text": cfg.reply}},
		}})
		writeLine(map[string]any{
			"type": "result", "subtype": "success", "session_id": sid,
			"is_error": false, "num_turns": len(texts), "duration_ms": 100, "result": cfg.reply,
		})
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var probe struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(line), &probe); err != nil {
			continue // 与真 CLI 一致：畸形行忽略
		}
		if probe.Type == "control_request" {
			// interrupt：回执 control_response（research 第 7 节）。
			writeLine(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success",
			}})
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
		}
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
			turn = time.AfterFunc(initDelay, func() {
				// 阶段一出 init 与当下全部待发消息的回显，并清空队列；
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
					mu.Unlock()
					emitResult(sid, steered)
				})
			})
			turn = nil // 生命周期由 AfterFunc 自管，这里不留引用
		}
	}
	// stdin EOF：跑完当前轮退出（research 第 7 节）。
	if turn != nil {
		turn.Stop()
	}
	os.Exit(0)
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

func writeLine(v map[string]any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	fmt.Println(string(raw))
}

// newUUID 生成 v4 UUID（分叉续开的新会话 ID）。
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
