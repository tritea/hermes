// 尾部同步（票 64 方案 B，spec 决策 72）：读记录文件尾部（最近 200 条 /
// 256 KiB，沿用票 49 的裁剪与票 54 的超长行规则），按票 20、54 的解析规则
// 折算，逐条带 uuid 上传。触发两处：收到 `session.follow` 时（同步 worker
// 串行做）；行已有消息时的 spawn（取代“只在 import_history 时回填”）。
// 超出上限的更早内容不传，也不加提示行（用户：“只显示最新的 N 条就可以”）。
// 来源标注：markLocal=true 带 origin=local_window；import_history=true 的
// 第一次同步不带（等同票 20 的回填）。落审计 `follow.sync`（行 ID、条数，
// count 为 0 也记）。
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 尾部同步的读取窗口参数：首次读末尾 256 KiB（与 messages.append 的分帧预
// 算同源）；窗内完整行不足 syncTailMinLines 且未到文件头就翻倍再读，上限
// maxWatchReadBytes（8 MiB，与监视器单轮上限一致）。
const (
	syncTailWindow   = 256 << 10
	syncTailMinLines = 200
)

// readTranscriptTail 读记录文件的尾部窗口：返回完整行组成的窗口字节（以换
// 行收尾）与监视器起点。文件缺失不是错误（返回空窗口、offset 0：新建行的
// 常态，监视器从 0 起增量）。完整行不足 syncTailMinLines 且未到文件头时窗口
// 翻倍再读，至多 maxWatchReadBytes（防炸）。
//
// 三处边界：窗口起点前一字节是换行时首行是完整的，不丢（否则丢掉一条完整
// 记录）；文件末尾是没写完的半行（没有换行、还不是一条完整的 JSON）时不同
// 步它，起点落在这一行的开头，由监视器等它写完再读；最后一行完整但没有换
// 行时照常同步。
func readTranscriptTail(path string) (data []byte, offset int64, err error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("stat transcript for tail sync: %w", err)
	}
	size := info.Size()
	if size == 0 {
		return nil, 0, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("open transcript for tail sync: %w", err)
	}
	defer f.Close()
	window := int64(syncTailWindow)
	if window > size {
		window = size
	}
	for {
		start := size - window
		data, err = readSection(f, start, window)
		if err != nil {
			return nil, 0, err
		}
		// from 是窗口里第一处“整行开头”在文件里的位置。
		from := start
		if start > 0 && !precededByNewline(f, start) {
			// 窗口没有从文件头开始、且前一字节不是换行：首行被截去了上半
			// 段，丢掉它——折算看到的都是整行。
			if at := bytes.IndexByte(data, '\n'); at >= 0 {
				data = data[at+1:]
				from += int64(at) + 1
			} else {
				data = nil
				from = size
			}
		}
		lines, _ := splitTranscriptChunk(data)
		if len(lines) >= syncTailMinLines || start == 0 || window >= maxWatchReadBytes {
			return completeTail(data, from, size)
		}
		window *= 2
		if window > size {
			window = size
		}
	}
}

// readSection 读文件 [start, start+n) 这一段。
func readSection(f *os.File, start, n int64) ([]byte, error) {
	data, err := io.ReadAll(io.NewSectionReader(f, start, n))
	if err != nil {
		return nil, fmt.Errorf("read transcript tail: %w", err)
	}
	return data, nil
}

// precededByNewline 报告 start 位置的前一字节是不是换行（start 为 0 时为假）。
func precededByNewline(f *os.File, start int64) bool {
	one := make([]byte, 1)
	if _, err := f.ReadAt(one, start-1); err != nil {
		return false
	}
	return one[0] == '\n'
}

// completeTail 收尾：窗口的最后一行没写完就把它让给监视器（起点落到这一行
// 的开头），写完的补上换行交给按行切分。from 是窗口数据在文件里的起点，size
// 是读到的文件大小。
func completeTail(data []byte, from, size int64) ([]byte, int64, error) {
	offset := size
	if n := len(data); n > 0 && data[n-1] != '\n' {
		last := bytes.LastIndexByte(data, '\n')
		if !json.Valid(data[last+1:]) {
			// 没有换行收尾的最后一段还不是一条完整的 JSON：正在写，不同步。
			data = data[:last+1]
			offset = from + int64(len(data))
		} else {
			data = append(data, '\n')
		}
	}
	return data, offset, nil
}

// trimTail 是尾部裁剪的纯函数（票 49 的规则，从 backfillHistory 搬出）：
// 先按条数上限裁、再按序列化字节上限裁，都从最旧一端裁，顺序不变、最新一
// 条永不丢——单条自身超预算时保留它。返回裁剪后的尾部与丢弃的条数/字节。
func trimTail(msgs []transcriptMessage, limit, maxBytes int) (out []transcriptMessage, droppedCount, droppedBytes int) {
	out = msgs
	if limit > 0 && len(out) > limit {
		cut := len(out) - limit
		for _, msg := range out[:cut] {
			droppedCount++
			droppedBytes += len(msg.Text)
		}
		out = out[cut:]
	}
	// 字节上限：从最旧的一端继续裁剪（与 sendAppend 的计量口径一致）；
	// 最新一条永不丢弃。
	sizes := make([]int, len(out))
	total := appendFrameOverhead
	for i := range out {
		if raw, err := json.Marshal(out[i]); err == nil {
			sizes[i] = len(raw)
		} else {
			sizes[i] = len(out[i].Text) + len(out[i].UUID) + 256
		}
		total += sizes[i]
	}
	start := 0
	for len(out)-start > 1 && total > maxBytes {
		total -= sizes[start]
		droppedCount++
		droppedBytes += len(out[start].Text)
		start++
	}
	return out[start:], droppedCount, droppedBytes
}

// syncTailSkipLine 报告同步尾部要跳过的两类行（§0 第 6 条）：实时路径从不上
// 传的合成助手行（"No response requested." 等，票 40）与正文恰为打断标记的
// user 行（票 39 的痕迹；实时路径按证据移除）。不跳的话每次同步都会多出一条
// “本机窗口”行。监视器的直传模式用同一判定（两条路径口径一致）。
func syncTailSkipLine(line []byte) bool {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return false
	}
	if head.Type == "assistant" && isTranscriptOnlyAssistantLine(line) {
		return true
	}
	return head.Type == "user" && isInterruptMarkerUserLine(line)
}

// isInterruptMarkerUserLine 报告一行是不是“正文恰为打断标记的 user 行”（调
// 用方已确认行类型是 user）。
func isInterruptMarkerUserLine(line []byte) bool {
	for _, text := range transcriptUserTexts(line) {
		if text == interruptMarkerText {
			return true
		}
	}
	return false
}

// syncTail 同步一行对话的记录尾部：读窗 → 跳过两类行 → 按票 20/54 的解析
// 规则折算 → 票 49 裁剪 → 逐条带 uuid（C2）、markLocal 时带 origin=
// local_window → 锁内分配批内序号与 created_at。返回上传批量、监视器起点
// （读到的文件大小）、批内最早时间戳（审计材料）。文件缺失/为空返回空批量
// （不算错误）；读错误返回错误（调用方记日志，跟随不受影响）。审计
// follow.sync 每次同步落一条（count 为 0 也记）。
func (m *SessionManager) syncTail(rowID, sid, cwd string, markLocal bool) (batch []agentserver.IncomingMessage, offset int64, firstAt string, err error) {
	path := m.transcriptPath(cwd, sid)
	data, offset, err := readTranscriptTail(path)
	if err != nil {
		m.cfg.Log.Warn("tail sync skipped: transcript unreadable", "row_id", rowID, "path", path, "err", err)
		m.cfg.Audit.Record(AuditEntry{Action: "follow.sync", SessionRowID: rowID})
		return nil, 0, "", err
	}
	if len(data) > 0 {
		var fallback time.Time
		if info, statErr := os.Stat(path); statErr == nil {
			fallback = info.ModTime().UTC()
		}
		lines, _ := splitTranscriptChunk(data)
		kept := make([][]byte, 0, len(lines))
		for _, line := range lines {
			if syncTailSkipLine(line) {
				continue
			}
			kept = append(kept, line)
		}
		msgs, parseErr := parseTranscriptMessages(bytes.NewReader(bytes.Join(kept, []byte("\n"))), fallback, sid)
		if parseErr != nil {
			m.cfg.Log.Warn("tail sync truncated", "row_id", rowID, "path", path, "err", parseErr)
		}
		limit := m.cfg.BackfillLimit
		if limit <= 0 {
			limit = defaultBackfillLimit
		}
		msgs, droppedCount, droppedBytes := trimTail(msgs, limit, maxBackfillBytes)
		if droppedCount > 0 {
			m.cfg.Log.Info("tail sync trimmed to tail",
				"row_id", rowID, "dropped_messages", droppedCount, "dropped_bytes", droppedBytes)
		}
		batch = make([]agentserver.IncomingMessage, 0, len(msgs))
		m.mu.Lock()
		for _, msg := range msgs {
			if firstAt == "" {
				firstAt = uploadTime(msg.CreatedAt)
			}
			m.msgSeqCounter++
			im := agentserver.IncomingMessage{
				Role:        msg.Role,
				ContentType: msg.ContentType,
				Text:        msg.Text,
				Seq:         m.msgSeqCounter,
				CreatedAt:   uploadTime(msg.CreatedAt),
				UUID:        msg.UUID,
			}
			if markLocal {
				im.Origin = agentserver.MessageOriginLocalWindow
			}
			batch = append(batch, im)
		}
		m.mu.Unlock()
	}
	m.cfg.Audit.Record(AuditEntry{
		Action:       "follow.sync",
		SessionRowID: rowID,
		Count:        len(batch),
		FirstAt:      firstAt,
	})
	return batch, offset, firstAt, nil
}
