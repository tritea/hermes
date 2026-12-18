// 上传摘要的纯函数用例（remote-agent 票 11，spec 决策 16）：工具过程降噪
// ——MCP 工具剥 `mcp__server__` 前缀、参数按优先级挑最有信息量的一个；
// 工具结果一行化（~80 字），JSON 数组折成条数式描述。全部纯函数直测，
// TDD 先红后绿。
package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPToolShortName(t *testing.T) {
	assert.Equal(t, "web_search_prime", mcpToolShortName("mcp__web-search-prime__web_search_prime"), "剥掉 mcp__server__ 前缀只留工具名")
	assert.Equal(t, "Bash", mcpToolShortName("Bash"), "非 MCP 工具名原样返回")
	assert.Equal(t, "bare", mcpToolShortName("mcp__bare"), "只有 server 段时整段视为工具名")
}

// MCP 工具：参数按优先级挑最有信息量的一个，其余不上传（降噪边界）。
func TestSummarizeToolInput_MCPPicksFocusParam(t *testing.T) {
	// 搜索类（票面例）：search_query 含 query，其余参数（content_size/
	// location 等）不上传。
	summary := summarizeToolInput("mcp__web-search-prime__web_search_prime", map[string]any{
		"content_size": "medium",
		"location":     "cn",
		"search_query": "2026年12月12日 今日新闻",
	})
	assert.Equal(t, "search_query=2026年12月12日 今日新闻", summary)
}

func TestSummarizeToolInput_MCPPriorityOrder(t *testing.T) {
	assert.Equal(t, "query=q", summarizeToolInput("mcp__s__t", map[string]any{"query": "q", "prompt": "p", "url": "u"}), "query 优先于 prompt/url")
	assert.Equal(t, "prompt=p", summarizeToolInput("mcp__s__t", map[string]any{"prompt": "p", "url": "u", "command": "c"}), "prompt 优先于 url/command")
	assert.Equal(t, "file_path=C:/x/a.md", summarizeToolInput("mcp__s__t", map[string]any{"content": "正文", "file_path": "C:/x/a.md"}), "path 档按键名包含匹配 file_path")
}

func TestSummarizeToolInput_MCPLongValueTruncated(t *testing.T) {
	long := strings.Repeat("长", 300)
	summary := summarizeToolInput("mcp__s__search", map[string]any{"search_query": long, "secret_field": "sekrit"})
	assert.Contains(t, summary, "search_query=")
	assert.NotContains(t, summary, "sekrit", "非重点参数不上传（完整 input 不出代理）")
	assert.LessOrEqual(t, len([]rune(summary)), 100, "摘要保持一行")
}

func TestSummarizeToolInput_MCPNoFocusParam(t *testing.T) {
	assert.Equal(t, "（无关键参数）", summarizeToolInput("mcp__s__t", map[string]any{"foo": "bar"}), "优先级外的参数整体跳过")
	assert.Equal(t, "（无参数）", summarizeToolInput("mcp__s__t", map[string]any{}), "空参数维持既有占位")
}

// 非 MCP 工具维持现状：字段按名排序平铺（既有用例契约）。
func TestSummarizeToolInput_NonMCPUnchanged(t *testing.T) {
	summary := summarizeToolInput("Write", map[string]any{"file_path": "x.md", "content": "正文"})
	assert.Contains(t, summary, "content=")
	assert.Contains(t, summary, "file_path=")
}

// 工具结果：JSON 数组折成条数式描述（带首条短摘要），不再平铺大段 JSON。
func TestToolResultSummary_JSONArrayCounted(t *testing.T) {
	b := claudeBlock{Kind: "tool_result", Text: `[{"title":"第一条","content":"很长的正文"},{"title":"第二条"},{"title":"第三条"},{"title":"第四条"}]`}
	summary := toolResultSummary(b)
	assert.True(t, strings.HasPrefix(summary, "工具结果：4 条结果"), summary)
	assert.Contains(t, summary, "首条：第一条", "首条摘要取标题类键")
	assert.NotContains(t, summary, "很长的正文", "数组元素正文不上传")
}

func TestToolResultSummary_JSONArrayForms(t *testing.T) {
	assert.Equal(t, "工具结果：空结果（0 条）", toolResultSummary(claudeBlock{Kind: "tool_result", Text: "[]"}))
	assert.Equal(t, "工具结果：2 条结果，首条：a", toolResultSummary(claudeBlock{Kind: "tool_result", Text: `["a","b"]`}), "字符串数组同样折条数")
	pretty := toolResultSummary(claudeBlock{Kind: "tool_result", Text: "[\n  {\"title\": \"标题\"}\n]"})
	assert.Contains(t, pretty, "1 条结果", "带缩进换行的 JSON 照样 parse")
}

func TestToolResultSummary_ParseFailFallsBack(t *testing.T) {
	b := claudeBlock{Kind: "tool_result", Text: "[不是 JSON\n第二行"}
	assert.Equal(t, "工具结果：[不是 JSON 第二行", toolResultSummary(b), "parse 失败回退原文一行化")
}

func TestToolResultSummary_LongTextTruncated(t *testing.T) {
	b := claudeBlock{Kind: "tool_result", Text: strings.Repeat("长", 300)}
	summary := toolResultSummary(b)
	assert.LessOrEqual(t, len([]rune(summary)), 81, "一行化到 ~80 字（含省略号）")
	assert.True(t, strings.HasSuffix(summary, "…"), "截断带省略号")
}

func TestToolResultSummary_ErrorPrefixKept(t *testing.T) {
	assert.Equal(t, "工具出错：boom", toolResultSummary(claudeBlock{Kind: "tool_result", IsError: true, Text: "boom"}))
	errArr := toolResultSummary(claudeBlock{Kind: "tool_result", IsError: true, Text: `[{"error":"x"}]`})
	assert.True(t, strings.HasPrefix(errArr, "工具出错："), "出错前缀保留")
	assert.Contains(t, errArr, "1 条结果")
}

// 票 48（spec 决策 54 B）：工具调用只留工具名，不带任何参数——参数可能是
// 整段代码、整条命令或大文件内容，对读对话的人没有价值且最容易变大。前端
// 按“调用工具 ”前缀识别（冒号可有可无；无冒号时整段是工具名）。
func TestAssistantMessages_ToolUseNameOnly(t *testing.T) {
	ev := parseClaudeLine([]byte(`{"type":"assistant","session_id":"s-1","message":{"content":[
		{"type":"tool_use","name":"Bash","input":{"command":"echo hi"}}]}}`))
	msgs := assistantMessages(ev)
	require.Len(t, msgs, 1)
	assert.Equal(t, "调用工具 Bash", msgs[0].Text, "纯工具名，无冒号与参数")
	assert.Equal(t, "assistant", msgs[0].Role)
}

// MCP 工具同样只留剥过前缀的短名（名字本身仍展示）。
func TestAssistantMessages_MCPNameOnly(t *testing.T) {
	ev := parseClaudeLine([]byte(`{"type":"assistant","session_id":"s-1","message":{"content":[
		{"type":"tool_use","name":"mcp__web-search-prime__web_search_prime","input":{"search_query":"今日新闻","location":"cn"}}]}}`))
	msgs := assistantMessages(ev)
	require.Len(t, msgs, 1)
	assert.Equal(t, "调用工具 web_search_prime", msgs[0].Text, "MCP 前缀剥掉、参数不上传")
	assert.NotContains(t, msgs[0].Text, "：", "不带参数摘要")
}

// 成功的工具结果不上传任何内容（连摘要都不要）。
func TestUserMessages_SuccessfulToolResultDropped(t *testing.T) {
	ev := claudeEvent{Type: "user", Blocks: []claudeBlock{
		{Kind: "tool_result", Text: "ok"},
		{Kind: "tool_result", Text: `[{"title":"结果"}]`},
	}}
	assert.Empty(t, userMessages(ev), "成功结果不产生消息")
}

// 失败的工具结果只留“工具出错”（前端按“工具出错：”前缀识别为失败步骤，
// 冒号保留在文本契约里，内容不上传）。
func TestUserMessages_FailedToolResultWordOnly(t *testing.T) {
	ev := claudeEvent{Type: "user", Blocks: []claudeBlock{
		{Kind: "tool_result", IsError: true, Text: "exit code 1: 很长的诊断"},
	}}
	msgs := userMessages(ev)
	require.Len(t, msgs, 1)
	assert.Equal(t, "工具出错：", msgs[0].Text, "失败只留固定文案，不带内容")
	assert.Equal(t, "user", msgs[0].Role)
}

// 打断变体（票 39 证据）不受降噪影响：改写后的 tool_result 仍折成
// “工具结果：已停止”。
func TestUserMessages_InterruptedToolResultKeepsStoppedText(t *testing.T) {
	ev := claudeEvent{Type: "user", Blocks: []claudeBlock{
		{Kind: "tool_result", Text: "已停止"}, // stopmarker 的改写形态
	}}
	msgs := userMessages(ev)
	require.Len(t, msgs, 1)
	assert.Equal(t, "工具结果：已停止", msgs[0].Text)
}
