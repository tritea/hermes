// 超长行读取器（票 54，spec 决策 63）：替代 bufio.Scanner 的“一超即停”。
// 实时图片让 transcript 单行可达 66MiB（25MiB 原图的 base64 在一行里存两
// 份，plan §1 实测），旧上限一超即丢掉后面的全部消息。本读取器把单行上限
// 提到 72MiB，仍超限的行只保留头部、丢弃正文，但**继续读后面的行**；被丢
// 弃行的 uuid 从字节流里扫出来（transcript/stdout 两类行的 uuid 都排在巨
// 大的 message 正文之后，头部前缀里没有它，必须边丢弃边扫——这是对 plan
// A1“头部即含 uuid”假设的修正，见 upload/transcript/watch 的截断消息路径）。
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

const (
	// maxTranscriptLineBytes 是历史回填、stdout 与监视器共用的单行上限：
	// 实测 25MiB 原图的单行约 66.7MiB（base64 存两份），票里暂定的 64MiB
	// 装不下，故取 72MiB（spec 决策 63）。
	maxTranscriptLineBytes = 72 << 20
	// lineHeadBytes 是超限行保留的头部：够放截断消息所需的行类型与首个
	// text 字面量（uuid 不在此内，见文件头注释）。
	lineHeadBytes = 64 << 10
	// oversizedImageHeadBytes 是超限行判“这是一张过大的图片”的头部窗口
	// （票 54 评论 2：行头 8KiB 含 "type":"image" 即固定文案）。
	oversizedImageHeadBytes = 8 << 10
)

// lineInfo 是 Next 的一次读出结果：超限标记与被丢弃行的 uuid（正常行为
// 空——正常行由调用方 json 解析，不走这里的宽松扫描）。
type lineInfo struct {
	TooLong bool
	UUID    string
}

// lineReader 逐行读取，单行超过 max 字节即转入丢弃模式：保留前 head 字节、
// 其余丢弃直到换行，TooLong 置位后继续下一行。读错误包裹返回（不静默）。
type lineReader struct {
	br   *bufio.Reader
	max  int
	head int
	scan uuidScanner
}

// newLineReader 构造读取器；内部缓冲 1MiB（与旧 Scanner 的初始缓冲同量
// 级，超限判定与缓冲大小无关）。
func newLineReader(r io.Reader, maxBytes int) *lineReader {
	return &lineReader{
		br:   bufio.NewReaderSize(r, 1<<20),
		max:  maxBytes,
		head: lineHeadBytes,
	}
}

// Next 读出一行。返回的 line 在正常行是整行（含 \r 去除），在超限行是最多
// head 字节的行头。io.EOF 表示读尽；其它读错误包裹后返回。
func (lr *lineReader) Next() (line []byte, info lineInfo, err error) {
	lr.scan = uuidScanner{}
	var buf []byte
	tooLong := false
	// appendSeg 把一段字节计入本行：合计超过单行上限即转入丢弃模式——buf
	// 收缩到 lineHeadBytes 的头部，余下字节只喂 uuid 扫描。
	appendSeg := func(seg []byte) {
		if tooLong {
			return
		}
		room := lr.max - len(buf)
		if len(seg) > room {
			buf = append(buf, seg[:room]...)
			if len(buf) > lr.head {
				buf = buf[:lr.head]
			}
			tooLong = true
			return
		}
		buf = append(buf, seg...)
	}
	for {
		seg, readErr := lr.br.ReadSlice('\n')
		switch readErr {
		case nil:
			lr.scan.feed(seg)
			appendSeg(seg)
			return trimLineTail(buf), lineInfo{TooLong: tooLong, UUID: lr.scan.value}, nil
		case bufio.ErrBufferFull:
			lr.scan.feed(seg)
			appendSeg(seg)
		case io.EOF:
			if len(buf) == 0 && len(seg) == 0 && !tooLong {
				return nil, lineInfo{}, io.EOF
			}
			lr.scan.feed(seg)
			appendSeg(seg)
			return trimLineTail(buf), lineInfo{TooLong: tooLong, UUID: lr.scan.value}, nil
		default:
			return nil, lineInfo{}, fmt.Errorf("read transcript line: %w", readErr)
		}
	}
}

// trimLineTail 去掉行尾的换行与回车（Windows 写入可能是 \r\n）。
func trimLineTail(line []byte) []byte {
	for len(line) > 0 && (line[len(line)-1] == '\n' || line[len(line)-1] == '\r') {
		line = line[:len(line)-1]
	}
	return line
}

// headField 在行头里宽松扫描第一个 "<key>":"…" 的字符串值：顶层键在行首
// 几百字节内（stdout 首键即 type；记录行的 type 第 4 键），只用于超限行
// 的截断消息与身份登记，正常行不经过它。值原样带出（转义未解），调用方
// 需要可读文本时经 jsonUnquote。
func headField(head []byte, key string) (string, bool) {
	return headString(head, `"`+key+`"`)
}

// headString 是 headField 的实现：定位 keyPattern 之后跳过空白与冒号，捕获
// 一个 JSON 字符串字面量（含引号），解转义返回。逐个出现位置推进——与键
// 同名的“值”（如字符串恰为 "text"）后面没有冒号，跳过继续找真正的键。
func headString(head []byte, keyPattern string) (string, bool) {
	from := 0
	for {
		i := bytes.Index(head[from:], []byte(keyPattern))
		if i < 0 {
			return "", false
		}
		i += from
		pos := i + len(keyPattern)
		for pos < len(head) && isHeadSpace(head[pos]) {
			pos++
		}
		if pos >= len(head) || head[pos] != ':' {
			from = i + 1
			continue
		}
		pos++
		for pos < len(head) && isHeadSpace(head[pos]) {
			pos++
		}
		if pos >= len(head) || head[pos] != '"' {
			from = i + 1
			continue
		}
		lit, ok := captureQuoted(head, pos)
		if !ok {
			return "", false
		}
		return jsonUnquote(string(lit)), true
	}
}

func isHeadSpace(c byte) bool { return c == ' ' || c == '\t' }

// captureQuoted 从 head 的 start（恰在开引号上）捕获一个完整 JSON 字符串
// 字面量（含两端引号，处理 \" 转义）。
func captureQuoted(head []byte, start int) ([]byte, bool) {
	for pos := start + 1; pos < len(head); pos++ {
		switch head[pos] {
		case '\\':
			pos++ // 跳过转义的后一个字节
		case '"':
			return head[start : pos+1], true
		}
	}
	return nil, false
}

// jsonUnquote 解一个 JSON 字符串字面量的转义；解析失败原样返回（宽松扫描
// 的材料只用于截断消息，不值得失败）。
func jsonUnquote(lit string) string {
	var out string
	if err := json.Unmarshal([]byte(lit), &out); err != nil {
		return lit
	}
	return out
}

// headHasImageType 报告行头前 oversizedImageHeadBytes 里是否出现
// "type":"image"（票 54 评论 2：超限行据此折成固定文案，避免把 JSON 头原
// 样糊给用户）。
func headHasImageType(head []byte) bool {
	n := len(head)
	if n > oversizedImageHeadBytes {
		n = oversizedImageHeadBytes
	}
	return bytes.Contains(head[:n], []byte(`"type":"image"`))
}

// uuidScanner 在字节流里扫描第一个 "uuid":"<值>"（票 54：超限行仍要登记
// 身份，否则监视器把它误判成本机窗口写入）。逐块 feed，跨块边界的键与值
// 都能拼出；值超过 uuidCaptureMaxBytes 即判定不是 uuid 形态，停止扫描。
// 每一行都会喂给它（readEvents/transcript/watch 三路共用），正常行不含
// "uuid":" 形态时只是一次 bytes.Index 级的廉价扫描。
type uuidScanner struct {
	carry     []byte // 上一块结尾的若干字节（键可能跨块）
	capturing bool
	capture   []byte
	value     string
	done      bool
}

// uuidKeyPattern 是扫描目标（紧凑 JSON，CLI 实测形态）；uuidCaptureMaxBytes
// 是值的捕获上限（uuid 是 36 字符）。
var uuidKeyPattern = []byte(`"uuid":"`)

const uuidCaptureMaxBytes = 64

// feed 处理一块被丢弃的字节；扫到值即 done。
func (s *uuidScanner) feed(chunk []byte) {
	if s.done {
		return
	}
	pos := 0
	for pos < len(chunk) && !s.done {
		if s.capturing {
			rel := bytes.IndexByte(chunk[pos:], '"')
			if rel < 0 {
				s.capture = append(s.capture, chunk[pos:]...)
				if len(s.capture) > uuidCaptureMaxBytes {
					s.done = true // 不是 uuid 形态：整行放弃
				}
				return
			}
			s.capture = append(s.capture, chunk[pos:pos+rel]...)
			if len(s.capture) <= uuidCaptureMaxBytes {
				s.value = string(s.capture)
			}
			s.done = true
			return
		}
		if end := indexUUIDKey(s.carry, chunk[pos:]); end >= 0 {
			s.carry = s.carry[:0]
			s.capturing = true
			s.capture = s.capture[:0]
			pos += end // 值从 pattern 之后开始
			continue
		}
		s.updateCarry(chunk[pos:])
		return
	}
}

// updateCarry 保留末尾 len(uuidKeyPattern)-1 字节：键可能恰好跨块。
func (s *uuidScanner) updateCarry(rest []byte) {
	keep := len(uuidKeyPattern) - 1
	combined := len(s.carry) + len(rest)
	switch {
	case combined < keep:
		s.carry = append(s.carry, rest...)
	case len(rest) >= keep:
		s.carry = append(s.carry[:0], rest[len(rest)-keep:]...)
	default:
		tail := rest
		s.carry = append(s.carry[:0], s.carry[len(s.carry)+len(tail)-keep:]...)
		s.carry = append(s.carry, tail...)
	}
}

// indexUUIDKey 报告 `"uuid":"` 在 carry+rest 里结束的位置（rest 内的偏移，
// 即 pattern 消耗的 rest 字节数）；不存在返回 -1。
func indexUUIDKey(carry, rest []byte) int {
	patternLen := len(uuidKeyPattern)
	if i := bytes.Index(rest, uuidKeyPattern); i >= 0 {
		return i + patternLen
	}
	for k := 1; k <= len(carry) && k < patternLen; k++ {
		if !bytes.Equal(carry[len(carry)-k:], uuidKeyPattern[:k]) {
			continue
		}
		need := patternLen - k
		if len(rest) >= need && bytes.Equal(rest[:need], uuidKeyPattern[k:]) {
			return need
		}
	}
	return -1
}
