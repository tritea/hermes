// transcript 行的纯函数判定材料（票 33/38/40 引入，票 64 起从 watch.go 搬
// 出——watch.go 不再堆行数；同步尾部（follow_sync.go）也要用同一套识别）。
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// transcriptUserTexts 用与上传同一套解析器（票 20）取一行 transcript 的
// user 文本（票 38）：监视器的“已发提示”匹配与外部行上传看的是同一个文
// 本视图，两处解析漂移会让认领失真。返回各 text 块的 TrimSpace 结果（空
// 文本跳过——空白文本不登记也不认领）。票 54：只看 ContentType=="text"，
// 占位与摘要不进认领材料（决策 64 起工具摘要已不上传，材料里本就不该有）。
func transcriptUserTexts(raw []byte) []string {
	msgs, _ := parseTranscriptMessages(bytes.NewReader(raw), time.Time{}, "")
	var texts []string
	for _, msg := range msgs {
		if msg.Role != "user" || msg.ContentType != "text" {
			continue
		}
		if t := strings.TrimSpace(msg.Text); t != "" {
			texts = append(texts, t)
		}
	}
	return texts
}

// transcriptOnlyAssistantTexts 是“CLI 只写 transcript、从不上 stdout”的合
// 成助手行文本清单（票 40 复核，2026-12-16 实测三例）：续开一个末轮被打断
// 的会话时，CLI 会写一行正文恰为 "No response requested." 的助手行收尾悬
// 挂轮（isApiErrorMessage），stdout 永远没有对应事件——观察期救不了它（没
// 有 uuid 会注册），到点即被误判外部行（假分叉提示 + 以 origin=local_window
// 重复上传）。这类行跳过全部判定：不判外部、不挂观察、身份不登记，监视器
// 从不上传；若模型真答出同样文本，它经 stdout 正常上传（handleEvent 不感
// 知本表）。文本契约只增不改：未来再发现同类合成行时往这里加。
var transcriptOnlyAssistantTexts = map[string]bool{
	"No response requested.": true,
}

// transcriptAssistantTexts 取一行 transcript 的 assistant 文本（与上传同一
// 套解析器；TrimSpace、空文本跳过）——transcript-only 合成行的识别材料。
func transcriptAssistantTexts(raw []byte) []string {
	msgs, _ := parseTranscriptMessages(bytes.NewReader(raw), time.Time{}, "")
	var texts []string
	for _, msg := range msgs {
		if msg.Role != "assistant" || msg.ContentType != "text" {
			continue
		}
		if t := strings.TrimSpace(msg.Text); t != "" {
			texts = append(texts, t)
		}
	}
	return texts
}

// isTranscriptOnlyAssistantLine 报告一行 assistant 是否是“只写 transcript、
// 从不上 stdout”的 CLI 合成行：正文（同一套解析器，TrimSpace）命中已知清
// 单即真。
func isTranscriptOnlyAssistantLine(raw []byte) bool {
	for _, text := range transcriptAssistantTexts(raw) {
		if transcriptOnlyAssistantTexts[text] {
			return true
		}
	}
	return false
}

// watchLineIdentity 计算行的身份键：uuid 优先（自己事件的注册键与之同源）；
// 行内无 uuid 时退化为整行 SHA-256（跨轮询稳定，去重仍成立）。raw 持行字节
// （票 54 审查：哈希直吃 []byte，不为身份键复制整行）。
func watchLineIdentity(raw []byte, uuid string) string {
	if uuid != "" {
		return uuid
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
