// 事件的归一化上传（票 02）：把 CLI 的 stream-json 事件折算成
// messages.append 批量里的消息。安全边界（spec 3 决策 7）：tool_use 只上传
// 工具名加一行摘要，完整 input 不出本机；tool_result 只留一行摘要。
package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// uploadMessage 是一条待上传的消息（agentserver.IncomingMessage 的构造料）。
type uploadMessage struct {
	Role        string
	ContentType string
	Text        string
}

// summaryLimit 是工具摘要与工具结果摘要的长度上限（runes）：一行足够
// 对照，完整内容留在本机不出代理。
const summaryLimit = 200

// normalizeEvent 把一条 CLI 事件折算成 0..n 条上传消息。返回：
//   - msgs：要上传的消息（可空——init/stream_event 等不上传）
//   - sessionID：事件携带的会话键（system/init 与所有事件公共字段；分叉
//     续开后的新 ID 从这里发现）
func normalizeEvent(ev claudeEvent) (msgs []uploadMessage, sessionID string) {
	switch ev.Type {
	case "assistant":
		return assistantMessages(ev), ev.SessionID
	case "user":
		return userMessages(ev), ev.SessionID
	case "result":
		return resultMessages(ev), ev.SessionID
	default:
		// system(init/api_retry/hook_*)、stream_event、control_response
		// 不进消息流：会话键经事件公共字段上报，其余是内部过程。
		return nil, ev.SessionID
	}
}

// assistantMessages 折算 assistant 事件：文本块聚合上传；tool_use 只留
// 工具名加一行摘要（spec 的安全要求）；thinking 不上传（内部推理）。
func assistantMessages(ev claudeEvent) []uploadMessage {
	var texts []string
	var msgs []uploadMessage
	for _, b := range ev.Blocks {
		switch b.Kind {
		case "text":
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		case "tool_use":
			msgs = append(msgs, uploadMessage{
				Role:        "assistant",
				ContentType: "text",
				Text:        fmt.Sprintf("调用工具 %s：%s", b.ToolName, summarizeToolInput(b.ToolInput)),
			})
		}
	}
	if len(texts) > 0 {
		msgs = append([]uploadMessage{{
			Role:        "assistant",
			ContentType: "text",
			Text:        strings.Join(texts, "\n\n"),
		}}, msgs...)
	}
	return msgs
}

// userMessages 折算 user 事件：文本块（stdin 回显或系统注入）照传
// role=user；tool_result 只留一行摘要；其余块忽略。
func userMessages(ev claudeEvent) []uploadMessage {
	var msgs []uploadMessage
	for _, b := range ev.Blocks {
		switch b.Kind {
		case "text":
			if b.Text != "" {
				msgs = append(msgs, uploadMessage{Role: "user", ContentType: "text", Text: b.Text})
			}
		case "tool_result":
			msgs = append(msgs, uploadMessage{Role: "user", ContentType: "text", Text: toolResultSummary(b)})
		}
	}
	return msgs
}

// resultMessages 折算 result 事件：轮边界以 system 角色透出（web 端三种
// 角色气泡都渲染）；错误结果附 errors（排障可见）。
func resultMessages(ev claudeEvent) []uploadMessage {
	var b strings.Builder
	fmt.Fprintf(&b, "本轮结束（%s，%d 轮，耗时 %.1fs）",
		ev.Subtype, ev.NumTurns, float64(ev.DurationMS)/1000)
	if ev.IsError && len(ev.Errors) > 0 {
		fmt.Fprintf(&b, "：%s", strings.Join(ev.Errors, "；"))
	}
	return []uploadMessage{{Role: "system", ContentType: "text", Text: b.String()}}
}

// toolResultSummary 把 tool_result 折成一行：错误标出，长文本截断。
func toolResultSummary(b claudeBlock) string {
	text := oneLine(b.Text)
	prefix := "工具结果"
	if b.IsError {
		prefix = "工具出错"
	}
	return truncate(fmt.Sprintf("%s：%s", prefix, text), summaryLimit)
}

// summarizeToolInput 把工具 input 折成一行摘要：按字段名排序取标量值，
// 嵌套结构只标类型占位——完整 input 永远不出代理（spec 安全边界）。
func summarizeToolInput(input map[string]any) string {
	if len(input) == 0 {
		return "（无参数）"
	}
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%s", k, scalarSummary(input[k])))
	}
	return truncate(strings.Join(parts, " "), summaryLimit)
}

// scalarSummary 把一个参数值折成短摘要。
func scalarSummary(v any) string {
	switch t := v.(type) {
	case string:
		return truncate(oneLine(t), 80)
	case float64:
		return strings.TrimSuffix(fmt.Sprintf("%v", t), ".0")
	case nil:
		return "null"
	case bool:
		return fmt.Sprintf("%v", t)
	case []any:
		return fmt.Sprintf("[…%d 项]", len(t))
	case map[string]any:
		return fmt.Sprintf("{…%d 键}", len(t))
	default:
		return "…"
	}
}

// oneLine 把多行文本折成一行（换行转空格，压缩连续空白）。
func oneLine(s string) string {
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

// truncate 按 rune 截断并加省略号。
func truncate(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

// uploadTime 取上传消息的 created_at（RFC3339，UTC）。
func uploadTime(now time.Time) string { return now.UTC().Format(time.RFC3339) }
