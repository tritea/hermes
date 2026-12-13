// 本机 transcript 的历史解析（票 20，spec 决策 32）：接管/续开带
// import_history 时，代理读取 ~/.claude/projects/<编码目录>/<会话ID>.jsonl，
// 把其中的 user/assistant 历史按原顺序、原 timestamp 折算成可上传消息
// （messages.append 正常路径落库）。转写规则与实况上传同一套（upload.go）：
// thinking 与内部结构不上传，tool_use 折一行摘要，tool_result 一行摘要；
// 文本不截断（历史正文是网页要显示的内容）。解析是纯函数（reader 注入，
// 不碰磁盘），坏行/空行跳过、行数有防炸上限。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// maxTranscriptLines 是单份 transcript 的扫描行数上限：与可续开扫描
// （parseTranscriptMeta）同一量级的防炸上限，超过即停——历史上万行的
// 极端会话不回填全部，防御异常文件（正常对话远达不到）。
const maxTranscriptLines = 5000

// transcriptMessage 是回填上传的一条历史消息。
type transcriptMessage struct {
	Role      string
	Text      string
	CreatedAt time.Time
}

// transcriptContent 是 transcript 消息 content 块的最小视图（与 claudeBlock
// 对齐，供复用 upload.go 的摘要规则）。
type transcriptContent struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   map[string]any  `json:"input"`
	IsError bool            `json:"is_error"`
	Content json.RawMessage `json:"content"`
}

// parseTranscriptMessages 把 transcript 全文解析成可上传的历史消息：assistant
// 文本块聚合、tool_use 折摘要行；user 文本逐块成消息、tool_result 折一行
// 摘要；thinking 与其余内部结构跳过。时间戳取各行的 timestamp（RFC3339），
// 缺失沿用上一条的，首条缺失回退 fallback（调用方给文件 mtime）。坏行/
// 空行跳过；返回解析错误（超长行/读错误），调用方保留已解析消息并记日志
// （与 parseTranscriptMeta 同一取舍）。
func parseTranscriptMessages(r io.Reader, fallback time.Time) ([]transcriptMessage, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var (
		out  []transcriptMessage
		last = fallback
	)
	for lines := 0; scanner.Scan() && lines < maxTranscriptLines; lines++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if ts := transcriptTimestamp(line); !ts.IsZero() {
			last = ts
		}
		var raw transcriptLine
		if err := json.Unmarshal([]byte(line), &raw); err != nil || (raw.Type != "user" && raw.Type != "assistant") {
			continue
		}
		content, ok := transcriptContentOf(raw.Message.Content)
		if !ok {
			continue
		}
		out = append(out, transcriptLineMessages(raw.Type, content, last)...)
	}
	return out, scanner.Err()
}

// transcriptContentOf 把 content 字段折成块视图：字符串形态折成单 text 块，
// 块数组形态原样解；都失败按“没有可上传内容”处理。
func transcriptContentOf(raw json.RawMessage) ([]transcriptContent, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return []transcriptContent{{Type: "text", Text: s}}, true
	}
	var blocks []transcriptContent
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, false
	}
	return blocks, true
}

// transcriptLineMessages 把一行 transcript 的 content 折成上传消息（折算
// 规则与实况的 assistantMessages/userMessages 同一套，upload.go）：assistant
// 文本聚合在最前、工具摘要随后；user 逐块按原顺序。
func transcriptLineMessages(lineType string, content []transcriptContent, at time.Time) []transcriptMessage {
	var out []transcriptMessage
	if lineType == "assistant" {
		var texts []string
		for _, b := range content {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) != "" {
					texts = append(texts, b.Text)
				}
			case "tool_use":
				out = append(out, transcriptMessage{
					Role:      "assistant",
					Text:      fmt.Sprintf("调用工具 %s：%s", mcpToolShortName(b.Name), summarizeToolInput(b.Name, b.Input)),
					CreatedAt: at,
				})
			}
		}
		if len(texts) > 0 {
			joined := transcriptMessage{
				Role:      "assistant",
				Text:      strings.Join(texts, "\n\n"),
				CreatedAt: at,
			}
			out = append([]transcriptMessage{joined}, out...)
		}
		return out
	}
	// user 行：文本逐块成消息，tool_result 折一行摘要（角色随行）。
	for _, b := range content {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				out = append(out, transcriptMessage{Role: "user", Text: b.Text, CreatedAt: at})
			}
		case "tool_result":
			out = append(out, transcriptMessage{
				Role:      "user",
				Text:      toolResultSummary(claudeBlock{Kind: "tool_result", Text: toolResultText(b.Content), IsError: b.IsError}),
				CreatedAt: at,
			})
		}
	}
	return out
}
