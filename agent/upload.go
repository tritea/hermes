// 事件的归一化上传（票 02）：把 CLI 的 stream-json 事件折算成
// messages.append 批量里的消息。安全边界（spec 3 决策 7）：tool_use 只上传
// 工具名加一行摘要，完整 input 不出本机；tool_result 只留一行摘要。
package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// uploadMessage 是一条待上传的消息（agentserver.IncomingMessage 的构造料）。
// UUID 是幂等键（票 64，C2）：`<行uuid>#N`（N 是这一行/事件折算出的消息序
// 号，从 0 起）；实时路径取 stdout 事件的 uuid，result/system 行不带。
type uploadMessage struct {
	Role        string
	ContentType string
	Text        string
	UUID        string
}

// 工具步骤行的文本契约（前端 chatToolSteps.ts 按这些前缀识别，只增不改）：
// 调用行是“调用工具 <短名>”（票 48 起不带参数）；失败结果行是固定的
// “工具出错：”（带冒号——前端的前缀就是这个，内容不上传）。
const (
	toolCallPrefix = "调用工具 "
	toolErrorLine  = "工具出错："
	// stoppedToolResultBody 是 stopmarker 对工具打断变体的改写正文（票 39）：
	// 折成摘要后是“工具结果：已停止”，降噪不能把它吞掉。
	stoppedToolResultBody = "已停止"
)

// summaryLimit 是工具摘要的长度上限（runes）：一行足够对照，完整内容留在
// 本机不出代理。
const summaryLimit = 200

// resultSummaryLimit 是工具结果摘要的长度上限（票 11）：一行 ~80 字，完整
// 结果留在本机，web 端只看过程不看全文。
const resultSummaryLimit = 80

// normalizeEvent 把一条 CLI 事件折算成 0..n 条上传消息。返回：
//   - msgs：要上传的消息（可空——init/stream_event 等不上传）
//   - sessionID：事件携带的会话键（system/init 与所有事件公共字段；分叉
//     续开后的新 ID 从这里发现）
//
// 票 64（C2）：assistant/user/line_skipped 的折算消息逐条带 `<uuid>#N` 幂
// 等键（N 是这一事件折算出的消息序号，从 0 起）；result/system 行不带。
func normalizeEvent(ev claudeEvent) (msgs []uploadMessage, sessionID string) {
	switch ev.Type {
	case "assistant":
		return withLineUUIDs(assistantMessages(ev), ev.UUID), ev.SessionID
	case "user":
		return withLineUUIDs(userMessages(ev), ev.UUID), ev.SessionID
	case "result":
		return resultMessages(ev), ev.SessionID
	case eventLineSkipped:
		// 票 54：超限行折一条截断消息（开头 200 字 + …；带图头部折固定文
		// 案），让网页看到“这一行没丢，只是太大”。会话键照常上报（监视
		// 器的身份登记靠 line_skipped 的 uuid）。票 64：截断消息带
		// `<uuid>#0`（记录路径同一行也恰好折一条，两路同键）。
		if msg, ok := truncatedLineMessage(ev.Raw); ok {
			return withLineUUIDs([]uploadMessage{msg}, ev.UUID), ev.SessionID
		}
		return nil, ev.SessionID
	default:
		// system(init/api_retry/hook_*)、stream_event、control_response
		// 不进消息流：会话键经事件公共字段上报，其余是内部过程。
		return nil, ev.SessionID
	}
}

// withLineUUIDs 给一行/一个事件折算出的消息逐条编号幂等键（票 64，§0 第 5
// 条）：`<行uuid>#N`，N 是这一行折算出的消息序号（0 起、文档序），不是内
// 容块下标——同一个块能折出多条（tool_result 里的多张图），按下标会撞号，
// 第二条会被服务端去重吞掉。行 uuid 缺失（老版本 CLI）不带，维持旧语义。
func withLineUUIDs(msgs []uploadMessage, lineUUID string) []uploadMessage {
	if lineUUID == "" || len(msgs) == 0 {
		return msgs
	}
	for i := range msgs {
		msgs[i].UUID = fmt.Sprintf("%s#%d", lineUUID, i)
	}
	return msgs
}

// assistantMessages 折算 assistant 事件：文本块聚合上传；tool_use 只留
// 工具名加一行摘要（spec 的安全要求）；thinking 不上传（内部推理）。
func assistantMessages(ev claudeEvent) []uploadMessage {
	var texts []string
	var msgs []uploadMessage
	for _, b := range ev.Blocks {
		switch b.Kind {
		case "text":
			// 票 64：空白判定与 transcript 折算路径对齐（TrimSpace）——空白
			// text 块两边都不上传，两路的 uuid 序号才不会错位。
			if strings.TrimSpace(b.Text) != "" {
				texts = append(texts, b.Text)
			}
		case "tool_use":
			// 票 48（spec 决策 54 B）：只留工具名，不上传任何参数——参数可能
			// 是整段代码、整条命令或大文件内容，对读对话的人没有价值，而且是
			// 最容易变大的来源。前端按“调用工具 ”前缀识别步骤行（无冒号时整段
			// 就是工具名），MCP 剥前缀的短名照旧展示。
			msgs = append(msgs, uploadMessage{
				Role:        "assistant",
				ContentType: "text",
				Text:        toolCallPrefix + mcpToolShortName(b.ToolName),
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

// oversizedImageText 是超限行带图头部的固定文案（票 54 评论 2：避免把
// JSON 头原样糊给用户）。
const oversizedImageText = "（一张过大的图片，网页不显示）"

// userMessages 折算 user 事件：文本块（stdin 回显或系统注入）照传
// role=user；tool_result 按票 48 口径；其余块忽略。票 54：图片块先行折成
// content_type=image 占位（文档顺序计数，n 与取图方同口径），占位排在同
// 一事件的文本行之前。
func userMessages(ev claudeEvent) []uploadMessage {
	var msgs []uploadMessage
	n := 0
	for _, b := range ev.Blocks {
		// 图片占位在前：顶层 image 块与 tool_result 嵌套图片都计入 n
		// （与 imagefetch 的定位枚举一字不差）。sid/line 缺一不可——占位
		// 指向不到的图在网页上也无法取。
		if b.Image != nil {
			if msg, ok := imagePlaceholderMsg(ev, n, *b.Image); ok {
				msgs = append(msgs, msg)
				n++
			}
		}
		for _, img := range b.Images {
			if msg, ok := imagePlaceholderMsg(ev, n, img); ok {
				msgs = append(msgs, msg)
				n++
			}
		}
		switch b.Kind {
		case "text":
			// 票 64：空白判定与 transcript 折算路径对齐（TrimSpace）。
			if strings.TrimSpace(b.Text) != "" {
				msgs = append(msgs, uploadMessage{Role: "user", ContentType: "text", Text: b.Text})
			}
		case "tool_result":
			// 票 48：成功的工具结果不上传（连摘要都不要）；失败只留固定文案
			// “工具出错：”（内容对读对话的人没有价值）。打断变体是例外：
			// stopmarker 把它改写成“已停止”，仍要折成“工具结果：已停止”
			// （票 39 证据，前端认这个前缀）。
			switch {
			case !b.IsError && b.Text == stoppedToolResultBody:
				msgs = append(msgs, uploadMessage{Role: "user", ContentType: "text", Text: toolResultSummary(b)})
			case b.IsError:
				msgs = append(msgs, uploadMessage{Role: "user", ContentType: "text", Text: toolErrorLine})
			}
		}
	}
	return msgs
}

// imagePlaceholderMsg 折一条图片占位上传消息（role=user，与“工具出错：”
// 同角色）；sid/line 缺失时跳过。
func imagePlaceholderMsg(ev claudeEvent, n int, img imageBlock) (uploadMessage, bool) {
	if ev.SessionID == "" || ev.UUID == "" {
		return uploadMessage{}, false
	}
	text := imagePlaceholder(ev.SessionID, ev.UUID, n, imageMetaOf(img))
	if text == "" {
		// 定位材料不合服务端契约：不出坏占位（自检在 imagePlaceholder 内，
		// 票 54 审查——坏占位会被服务器整帧拒掉且水位不前进）。
		return uploadMessage{}, false
	}
	return uploadMessage{
		Role:        "user",
		ContentType: "image",
		Text:        text,
	}, true
}

// truncatedLineMessage 把超限行的保留头部折成一条上传消息（票 54，spec 决
// 策 63）：行头 8KiB 含 "type":"image" → 固定文案；否则首个 text 字面量的
// 前 200 字；再否则行头本身的前 200 字。统一“…”收尾；行类型不是
// user/assistant 时无消息。
func truncatedLineMessage(head []byte) (uploadMessage, bool) {
	typ, ok := headField(head, "type")
	if !ok || (typ != "user" && typ != "assistant") {
		return uploadMessage{}, false
	}
	msg := uploadMessage{Role: typ, ContentType: "text"}
	if headHasImageType(head) {
		msg.Text = oversizedImageText
		return msg, true
	}
	if lit, ok := headFirstTextLiteral(head); ok {
		msg.Text = truncate(jsonUnquote(lit), summaryLimit)
		return msg, true
	}
	msg.Text = truncate(string(head), summaryLimit)
	return msg, true
}

// headFirstTextLiteral 取头部里第一个 "text":"…" 字面量（含引号的原始字
// 段，调用方经 jsonUnquote 解转义）。
func headFirstTextLiteral(head []byte) (string, bool) {
	return headString(head, `"text"`)
}

// stopTurnSubtype 是“代理侧请求的停止”在轮次结束行里的 subtype 文案（票 39
// 契约：与成功态同一模板，只是 subtype 换成中文“已停止”，不带 errors 附言；
// 网页侧按这个固定格式收敛）。
const stopTurnSubtype = "已停止"

// turnEndText 折算轮次结束系统行的正文（票 34 的固定模板；票 39 的“已停止”
// 形态共用同一模板，保证两侧对账同一把尺子）。
func turnEndText(subtype string, numTurns int, durationMS int64) string {
	return fmt.Sprintf("本轮结束（%s，%d 轮，耗时 %.1fs）", subtype, numTurns, float64(durationMS)/1000)
}

// resultMessages 折算 result 事件：轮边界以 system 角色透出（web 端三种
// 角色气泡都渲染）；错误结果附 errors（排障可见）。
func resultMessages(ev claudeEvent) []uploadMessage {
	text := turnEndText(ev.Subtype, ev.NumTurns, ev.DurationMS)
	if ev.IsError && len(ev.Errors) > 0 {
		text = fmt.Sprintf("%s：%s", text, strings.Join(ev.Errors, "；"))
	}
	return []uploadMessage{{Role: "system", ContentType: "text", Text: text}}
}

// stoppedResultMessages 折算“由代理侧请求的停止”收尾的 result（票 39，
// spec 决策 47）：用户自己点的停止不是错误——与成功态同一模板、subtype 换
// 成“已停止”，不带 errors 附言（CLI 的原始诊断不进对话时间线）；真实错误
// 的轮次不走这里，完整原文照旧（票 34 的规则不变）。
func stoppedResultMessages(ev claudeEvent) []uploadMessage {
	return []uploadMessage{{Role: "system", ContentType: "text", Text: turnEndText(stopTurnSubtype, ev.NumTurns, ev.DurationMS)}}
}

// toolResultPrefix/toolErrorPrefix 是 tool_result 摘要的两种前缀（票 11 的
// 文本契约，toolResultSummary 产出）；票 39 的工具打断变体只可能藏在这两
// 种摘要里，stopmarker.go 按前缀识别。
const (
	toolResultPrefix = "工具结果："
	toolErrorPrefix  = "工具出错："
)

// toolResultSummary 把 tool_result 折成一行（票 11）：错误标出，JSON 数组
// 折成条数式描述（前端折叠展示，完整结果不出代理），其余文本一行化截断
// 到 ~80 字。
func toolResultSummary(b claudeBlock) string {
	prefix := toolResultPrefix
	if b.IsError {
		prefix = toolErrorPrefix
	}
	return truncate(prefix+compactResultText(b.Text), resultSummaryLimit)
}

// compactResultText 把结果正文折成短摘要：能 parse 成 JSON 数组时改条数式
// 描述（带首条短摘要，一眼可辨），parse 失败回退原文一行化——多数工具
// 结果不是 JSON，不能因为降噪丢掉可读性（spec 决策 16）。
func compactResultText(text string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "[") {
		return oneLine(text)
	}
	var arr []any
	if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
		return oneLine(text)
	}
	if len(arr) == 0 {
		return "空结果（0 条）"
	}
	summary := fmt.Sprintf("%d 条结果", len(arr))
	if gist := resultItemGist(arr[0]); gist != "" {
		summary += "，首条：" + gist
	}
	return summary
}

// mcpParamPriority 是 MCP 工具参数的关注优先级（票 11）：只上传最有信息量
// 的一个参数，其余丢弃（完整 input 留在本机，安全边界不变）。匹配“键名
// 包含候选词”，覆盖 search_query 这类带业务前缀的键。
var mcpParamPriority = []string{"query", "prompt", "url", "command", "path", "file"}

// resultGistPriority 是 JSON 数组首条摘要的键优先级（票 11）：标题类在前、
// 长正文类垫底——首条摘要只求一眼可辨，不求完整。
var resultGistPriority = []string{"title", "name", "query", "command", "path", "url", "id", "content", "text"}

// focusKey 按候选优先级从对象里挑一个键：先精确同名（大小写不敏感），再
// 键名包含；同一档多个命中按字典序取最前，保持确定性。
func focusKey(input map[string]any, candidates []string) (string, bool) {
	for _, candidate := range candidates {
		var contains []string
		for k := range input {
			lower := strings.ToLower(k)
			if lower == candidate {
				return k, true
			}
			if strings.Contains(lower, candidate) {
				contains = append(contains, k)
			}
		}
		if len(contains) > 0 {
			sort.Strings(contains)
			return contains[0], true
		}
	}
	return "", false
}

// mcpToolShortName 剥掉 MCP 工具名的 `mcp__server__` 前缀只留工具名：步骤
// 行要的是短名（`web_search_prime`），服务器段是管道细节。
func mcpToolShortName(name string) string {
	if !strings.HasPrefix(name, "mcp__") {
		return name
	}
	trimmed := strings.TrimPrefix(name, "mcp__")
	if at := strings.LastIndex(trimmed, "__"); at >= 0 {
		return trimmed[at+2:]
	}
	return trimmed
}

// summarizeToolInput 把工具 input 折成一行摘要（票 11）：MCP 工具按优先级
// 挑最有信息量的一个参数，其余不上传；非 MCP 工具维持现状——按字段名排序
// 取标量值，嵌套结构只标类型占位。完整 input 永远不出代理（spec 安全边界）。
func summarizeToolInput(toolName string, input map[string]any) string {
	if len(input) == 0 {
		return "（无参数）"
	}
	if strings.HasPrefix(toolName, "mcp__") {
		if k, ok := focusKey(input, mcpParamPriority); ok {
			return truncate(fmt.Sprintf("%s=%s", k, scalarSummary(input[k])), summaryLimit)
		}
		// 优先级外的参数整体跳过：降噪的目的是少传，不是换个方式全传。
		return "（无关键参数）"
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

// resultItemGist 取 JSON 数组首条的短摘要：对象挑标题类键，标量直取——
// 条数之外的唯一信息点，超长截断。
func resultItemGist(item any) string {
	switch t := item.(type) {
	case string:
		return truncate(oneLine(t), 60)
	case map[string]any:
		if k, ok := focusKey(t, resultGistPriority); ok {
			return scalarSummary(t[k])
		}
		return ""
	default:
		return scalarSummary(item)
	}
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
