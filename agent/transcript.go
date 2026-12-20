// 本机 transcript 的历史解析（票 20，spec 决策 32；票 54 扩）：接管/续开带
// import_history 时，代理读取 ~/.claude/projects/<编码目录>/<会话ID>.jsonl，
// 把其中的 user/assistant 历史按原顺序、原 timestamp 折算成可上传消息
// （messages.append 正常路径落库）。转写规则与实况上传同一套（upload.go）：
// thinking 与内部结构不上传，tool_use 折一行摘要（票 54 起不带参数）、
// tool_result 一行摘要（票 54 起成功不上传、失败只留“工具出错：”），图片
// 块折成 content_type=image 占位（定位用被读文件自己的键与行 uuid）。
// 文本不截断（历史正文是网页要显示的内容）。解析是纯函数（reader 注入，
// 不碰磁盘），坏行/空行跳过、行数有防炸上限、超限行跳过继续（票 54）。
package main

import (
	"bytes"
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

// transcriptMaxLineBytes 是回填解析的单行上限（票 54 测试缝）：生产取
// maxTranscriptLineBytes；超限行折一条截断消息（开头 200 字 + …）后继续，
// 旧的 4MiB 一超即返会让后面的历史全部丢失。
var transcriptMaxLineBytes = maxTranscriptLineBytes

// transcriptMessage 是回填/尾部同步上传的一条历史消息。UUID 是幂等键（票
// 64，C2）：`<行uuid>#N`（N 是这一行折算出的消息序号，从 0 起）；行内无
// uuid 的行不带。
type transcriptMessage struct {
	Role        string
	ContentType string // text / image（占位）
	Text        string
	CreatedAt   time.Time
	UUID        string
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
	Source  json.RawMessage `json:"source"`
}

// parseTranscriptMessages 把 transcript 全文解析成可上传的历史消息：assistant
// 文本块聚合、tool_use 折摘要行；user 文本逐块成消息、tool_result 按票 48
// 口径（成功不上传、失败“工具出错：”），图片块折占位；thinking 与其余内部
// 结构跳过。时间戳取各行的 timestamp（RFC3339），缺失沿用上一条的，首条缺
// 失回退 fallback（调用方给文件 mtime）。坏行/空行跳过；超限行（票 54）折
// 一条截断消息后继续读；读错误返回（调用方保留已解析消息并记日志）。
// sid 是被读文件自己的记录键（占位定位材料；空串 = 纯文本用途，无占位）。
func parseTranscriptMessages(r io.Reader, fallback time.Time, sid string) ([]transcriptMessage, error) {
	lr := newLineReader(r, transcriptMaxLineBytes)
	var (
		out  []transcriptMessage
		last = fallback
	)
	for lines := 0; lines < maxTranscriptLines; {
		line, info, err := lr.Next()
		if err != nil {
			if err == io.EOF {
				return out, nil
			}
			return out, fmt.Errorf("read transcript: %w", err)
		}
		lines++
		if info.TooLong {
			// 超限行（票 54）：截断消息 + 继续。时间戳尽力从头部取（记录行
			// 的 timestamp 排在巨大正文之后，头部里多半没有——沿用上一条）。
			// 票 64：截断消息带 `<uuid>#0`（折一条，与实时路径的 line_skipped
			// 同键）。
			if msg, ok := truncatedLineMessage(line); ok {
				if ts := headTimestamp(line); !ts.IsZero() {
					last = ts
				}
				out = append(out, transcriptMessage{
					Role:        msg.Role,
					ContentType: msg.ContentType,
					Text:        msg.Text,
					CreatedAt:   last,
					UUID:        withLineUUIDSuffix(info.UUID, 0),
				})
			}
			continue
		}
		// 票 54 审查：行字节全程不落 string（一张图的单行 66MiB，转换即
		// 整行副本）——TrimSpace 是切片、json 直解 []byte。
		text := bytes.TrimSpace(line)
		if len(text) == 0 {
			continue
		}
		if ts := transcriptTimestamp(text); !ts.IsZero() {
			last = ts
		}
		var raw transcriptLine
		if err := json.Unmarshal(text, &raw); err != nil || (raw.Type != "user" && raw.Type != "assistant") {
			continue
		}
		content, ok := transcriptContentOf(raw.Message.Content)
		if !ok {
			continue
		}
		out = append(out, transcriptLineMessages(raw.Type, content, last, raw.UUID, sid)...)
	}
	return out, nil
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
// 文本聚合在最前、工具摘要随后；user 逐块按原顺序（图片占位先行，n 与取
// 图方同口径）。lineUUID 与 sid 是图片占位的定位材料（缺一不可）。票 64：
// 折算出的每条消息带 `<行uuid>#N` 幂等键（N 是这一行折算出的消息序号，从
// 0 起、文档序）——同步尾部与实时上传对齐，服务端按它去重。
func transcriptLineMessages(lineType string, content []transcriptContent, at time.Time, lineUUID, sid string) []transcriptMessage {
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
				// 决策 64/评论 7：历史 tool_use 与实时口径完全一致——只留
				// “调用工具 <名>”，参数不出本机。
				out = append(out, transcriptMessage{
					Role:        "assistant",
					ContentType: "text",
					Text:        toolCallPrefix + mcpToolShortName(b.Name),
					CreatedAt:   at,
				})
			}
		}
		if len(texts) > 0 {
			joined := transcriptMessage{
				Role:        "assistant",
				ContentType: "text",
				Text:        strings.Join(texts, "\n\n"),
				CreatedAt:   at,
			}
			out = append([]transcriptMessage{joined}, out...)
		}
		return numberLineMessages(out, lineUUID)
	}
	// user 行：文本逐块成消息；tool_result 按票 48 口径；图片占位按文档序
	// 计数（顶层 image 块与 tool_result 嵌套图片同序）。
	n := 0
	for _, b := range content {
		// 顶层 image 块与嵌套图片都要枚举（与实时路径同一口径）。
		if b.Type == "image" {
			// 只认 base64 source（与枚举口径一致，审查发现）。
			img, ok := imageBlockOfSourceFromRaw(b.Source)
			if ok {
				if msg, ok := transcriptImagePlaceholder(sid, lineUUID, n, at, img); ok {
					out = append(out, msg)
					n++
				}
			}
			continue
		}
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				out = append(out, transcriptMessage{Role: "user", ContentType: "text", Text: b.Text, CreatedAt: at})
			}
		case "tool_result":
			// 嵌套图片占位先行（与实时路径同口径），然后按票 48 折文本。
			if imgs, ok := contentImages(b.Content); ok {
				for _, img := range imgs {
					if msg, ok := transcriptImagePlaceholder(sid, lineUUID, n, at, img); ok {
						out = append(out, msg)
						n++
					}
				}
			}
			if b.IsError {
				out = append(out, transcriptMessage{
					Role:        "user",
					ContentType: "text",
					Text:        toolErrorLine,
					CreatedAt:   at,
				})
			}
		}
	}
	return numberLineMessages(out, lineUUID)
}

// numberLineMessages 给一行折算出的消息逐条编号幂等键（票 64，§0 第 5 条）：
// `<行uuid>#N`，N 是这一行折算出的消息序号（0 起、文档序），不是内容块下
// 标——同一个块能折出多条（tool_result 里的多张图），按下标会撞号。行
// uuid 缺失（老版本 CLI）不带，维持旧语义。
func numberLineMessages(out []transcriptMessage, lineUUID string) []transcriptMessage {
	if lineUUID == "" {
		return out
	}
	for i := range out {
		out[i].UUID = fmt.Sprintf("%s#%d", lineUUID, i)
	}
	return out
}

// withLineUUIDSuffix 折一条消息的幂等键后缀（票 64）：`<uuid>#N`；uuid 缺
// 失返回空串（不带，维持旧语义）。
func withLineUUIDSuffix(uuid string, n int) string {
	if uuid == "" {
		return ""
	}
	return fmt.Sprintf("%s#%d", uuid, n)
}

// transcriptImagePlaceholder 折一条占位历史消息；sid 或 lineUUID 缺失时跳
// 过（定位不可得）。
func transcriptImagePlaceholder(sid, lineUUID string, n int, at time.Time, img imageBlock) (transcriptMessage, bool) {
	if sid == "" || lineUUID == "" {
		return transcriptMessage{}, false
	}
	text := imagePlaceholder(sid, lineUUID, n, imageMetaOf(img))
	if text == "" {
		// 定位材料不合服务端契约：不出坏占位（自检在 imagePlaceholder 内）。
		return transcriptMessage{}, false
	}
	return transcriptMessage{
		Role:        "user",
		ContentType: "image",
		Text:        text,
		CreatedAt:   at,
	}, true
}

// imageBlockOfSourceFromRaw 从 transcript 块视图的 source RawMessage 折出
// imageBlock（只认 base64，与枚举口径一致）。
func imageBlockOfSourceFromRaw(raw json.RawMessage) (imageBlock, bool) {
	var src imageSource
	if err := json.Unmarshal(raw, &src); err != nil {
		return imageBlock{}, false
	}
	return imageBlockOfSource(&src)
}
