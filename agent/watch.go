// transcript 外部写入监视（票 33，spec 决策 41）：接管后本机旧窗口若又被使
// 用，会直接追加写同一份 transcript——这些消息既不上传网页、也不进远程上
// 下文，悄悄分叉。本监视器对托管中的会话轮询 transcript：发现不属于自己子
// 进程的**外部追加**时，把新行按票 20 的解析规则上传网页（role 随行、带
// origin=local_window 标注），首个外部批次插一条分叉提示（每会话一次），
// 并落本地审计。方向性限制（文档已写明）：外部行不注入远程 claude 上下文
// （CLI 无法向运行中的交互进程注入），旧窗口也看不到远程消息——本监视只保
// 证“分叉可见、数据不丢”。
//
// 判定依据（research/cli-capabilities §2 + 2026-12-14 单轮实测）：CLI 的
// stream-json 公共字段带 uuid，且 transcript 行与 stdout 事件共用同一
// uuid——自己子进程产出的行，其 uuid 必然已随事件流经 handleEvent 注册；
// uuid 对不上（或行内无 uuid，退化为整行哈希）的 user/assistant 文本行即
// 外部行。transcript 私有格式（sessionId/uuid 字段名）按 research §13 的立
// 场对待：只读需要的几个字段，不依赖其余结构。
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 轮询参数的默认值（测试缝：SessionConfig.WatchForeignGrace / WatchExitGrace
// 可收窄——真实默认在等不起 300ms/2min 的单测里跑不完）。
const (
	// watcherForeignGrace 是“自己事件的 uuid 注册”的复核窗口：轮询读到的新
	// 行若 uuid 判定时尚未注册，先等这一小段再复核一次——自己子进程的行
	// uuid 与 stdout 事件同值，事件处理与 transcript 写入同源同刻，宽限内的
	// 复核把“事件还在通道里排队”的极端时序挡在误报之外。
	watcherForeignGrace = 300 * time.Millisecond
	// watcherExitGrace 是进程退出后的继续监视宽限（票 33）：尾部写入（CLI
	// 退出前最后几行、或旧窗口在退出时刻附近的追加）仍要浮出。默认 2 分钟。
	watcherExitGrace = 2 * time.Minute
)

// watchNoteText 是首个外部批次上传的一条 role=system 分叉提示（文本契约只
// 增不改；每会话一次，后续批次只上传行）。
const watchNoteText = "检测到本机窗口在此对话被接管后仍有写入（已同步到网页）；请勿再用旧窗口继续此对话，以免两边分叉"

// 轮询的读取边界（防炸）：单次轮询最多读 8MB（余下留到下一轮），半行缓冲
// 超过 4MB 即弃（与票 20 解析器的单行上限一致——超长行本来就不可解析，滞
// 留只会白占内存）。
const (
	maxWatchReadBytes    = 8 << 20
	maxWatchPendingBytes = 4 << 20
)

// watchLineHead 是监视判定用的一行 transcript 头部视图（只取需要的字段，
// content 与其余结构不进内存视图——正文只在外部行上传时经票 20 的解析器）。
type watchLineHead struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	UUID      string `json:"uuid"`
}

// transcriptWatcher 是一个托管会话的 transcript 监视器。生命周期：spawn 时
// 起（startWatch），进程退出后再续 WatcherExitGrace（尾部写入仍要浮出），
// 管理器关闭（watchCtx 取消）即停。状态只在本协程读写（pollOnce 串行），
// 与会话共享的只有 sess.known（行身份集合，m.mu 内访问）。
type transcriptWatcher struct {
	mgr  *SessionManager
	sess *managedSession
	// ctx 是本监视器的取消信号（管理器 watchCtx 的子 ctx，同行重开时被替换）。
	ctx context.Context
	// interval 是轮询间隔（security.transcript_watch_interval）；foreignGrace
	// 与 exitGrace 是两个默认值的测试缝。
	interval     time.Duration
	foreignGrace time.Duration
	exitGrace    time.Duration
	// offset 是已消费的字节位置：会话开始时的文件大小（接管前的历史不是外
	// 部写入，票 20 的回填语义已覆盖）；文件截断时归零重读（known 集合去
	// 重，不会重复上传）。
	offset int64
	// pending 是半行缓冲：无换行符的残缺尾行留到下次轮询补齐后整行处理。
	pending string
	// lastPath 是当前监视目标：分叉续开换新会话键后路径随之切换，首次见到
	// 新文件时把偏移重置到当时大小（分叉拷贝的存量历史不是外部写入）。
	lastPath string
	// notified 标记分叉提示已插过（每会话一次）。
	notified bool
}

// watchHandle 是一行监视器在管理器登记表里的句柄（按会话行键控）：包一层
// 结构体才能做“这份登记还是不是我”的指针比较（CancelFunc 本身不可比较）。
type watchHandle struct {
	cancel context.CancelFunc
}

// startWatch 为托管会话启动 transcript 监视（票 33）：间隔非正即关闭（配置
// 逃生门）。监视器自持协程，随自己的 ctx 取消或退出宽限到期结束；进程退出
// 不立即停（尾部写入仍要浮出）。同一行重开（进程退出宽限内又续开）时先撤
// 旧监视器——旧监视器的宽限职责被新监视器整体接管（新偏移从当前文件大小
// 起），留着只会造成同一外部行的重复上传。
func (m *SessionManager) startWatch(sess *managedSession) {
	interval := m.cfg.Security.TranscriptWatchInterval
	if interval <= 0 {
		return // 监视关闭（配置逃生门；YAML 未写时 loadConfig 已落默认 5s）
	}
	m.mu.Lock()
	if prev := m.watchCancels[sess.rowID]; prev != nil {
		prev.cancel() // 同行重开：旧监视器让位（防重复上传）
	}
	ctx, cancel := context.WithCancel(m.watchCtx)
	handle := &watchHandle{cancel: cancel}
	m.watchCancels[sess.rowID] = handle
	m.mu.Unlock()
	w := m.newWatcher(sess)
	w.interval = interval
	w.ctx = ctx
	go func() {
		defer func() {
			m.mu.Lock()
			if m.watchCancels[sess.rowID] == handle {
				delete(m.watchCancels, sess.rowID)
			}
			m.mu.Unlock()
		}()
		w.run()
	}()
}

// newWatcher 构造监视器：偏移从会话开始时的文件大小起（历史不是外部写入）。
// 间隔由 startWatch 补齐（0 = 测试直连 pollOnce）。
func (m *SessionManager) newWatcher(sess *managedSession) *transcriptWatcher {
	grace := m.cfg.WatchForeignGrace
	if grace <= 0 {
		grace = watcherForeignGrace
	}
	exit := m.cfg.WatchExitGrace
	if exit <= 0 {
		exit = watcherExitGrace
	}
	w := &transcriptWatcher{
		mgr:          m,
		sess:         sess,
		foreignGrace: grace,
		exitGrace:    exit,
	}
	// 初始目标与偏移：接管前就存在的 transcript 从“现在的大小”起读——
	// 之前的历史不是外部写入。
	w.resetTarget()
	return w
}

// run 是监视主循环：到点轮询一次；进程退出后进入宽限（尾部写入仍浮出），
// 宽限到点或 ctx 取消即停。
func (w *transcriptWatcher) run() {
	tick := time.NewTicker(w.interval)
	defer tick.Stop()
	// done 是进程退出信号；收到后置 stopAt 并把通道置 nil（已关闭的通道会
	// 永远就绪，留着会让 select 空转）。
	done := w.sess.proc.Wait()
	var stopAt time.Time
	for {
		select {
		case <-w.ctx.Done():
			return // 管理器关闭/同行重开替换：立即停
		case <-done:
			stopAt = time.Now().Add(w.exitGrace)
			done = nil
		case <-tick.C:
			w.pollOnce()
			if !stopAt.IsZero() && !time.Now().Before(stopAt) {
				return // 宽限到点：尾部写入的窗口结束
			}
		}
	}
}

// pollOnce 执行一次轮询：读新增的完整行 → 识别外部行 → 按票 20 的规则解析
// 上传。测试直连（不跑轮询协程）。
func (w *transcriptWatcher) pollOnce() {
	m := w.mgr
	// 会话键可能已随分叉换新：每次轮询重定位目标文件。
	m.mu.Lock()
	cwd, sid := w.sess.cwd, w.sess.claudeSID
	m.mu.Unlock()
	if cwd == "" || sid == "" {
		return
	}
	path := m.transcriptPath(cwd, sid)
	if path != w.lastPath {
		// 目标切换（分叉）：首次见到新文件，偏移重置到当前大小——存量（分
		// 叉拷贝的历史）不是外部写入。
		w.lastPath = path
		w.resetTarget()
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		return // 文件还没出现/暂不可读：下轮再试（新会话首写前不存在是常态）
	}
	size := info.Size()
	if size == w.offset {
		return
	}
	if size < w.offset {
		w.offset = 0 // 截断/重建：从头重读；known 集合保证不重复上传
		w.pending = ""
	}
	// 单轮读取上限：增量太大时分轮消化（offset 只按读到的字节推进，剩余留
	// 到下一轮；行与行之间在字节层面切分，不会读出半条帧）。
	n := size - w.offset
	if n > maxWatchReadBytes {
		n = maxWatchReadBytes
	}
	newBytes, err := w.readRange(path, w.offset, n)
	if err != nil {
		m.cfg.Log.Warn("transcript watch read failed", "row_id", w.sess.rowID, "path", path, "err", err)
		return
	}
	lines, rest := splitTranscriptChunk(w.pending + newBytes)
	// 字节记账：本轮读到的文件字节全部计入已消费——半行尾也在这批字节里，
	// 只是挪进 pending 缓冲等补齐，下一轮从新的 offset 续读，不会重读重拼。
	w.offset += int64(len(newBytes))
	if len(rest) > maxWatchPendingBytes {
		// 半行缓冲超限（旧窗口写出了超长的单行）：与票 20 解析器的单行上限
		// 同一取舍——该行本来就不可解析，滞留只会白占内存，弃行记日志。
		m.cfg.Log.Warn("transcript watch dropped oversized partial line",
			"row_id", w.sess.rowID, "bytes", len(rest))
		rest = ""
	}
	w.pending = rest
	fallback := info.ModTime().UTC()
	w.classify(sid, lines, fallback)
}

// resetTarget 重置到当前目标的现状：偏移取当前文件大小（读不到按 0——新会
// 话的文件还没创建，此后的全部写入都按增量处理）。
func (w *transcriptWatcher) resetTarget() {
	w.pending = ""
	m := w.mgr
	m.mu.Lock()
	cwd, sid := w.sess.cwd, w.sess.claudeSID
	m.mu.Unlock()
	if cwd == "" || sid == "" {
		w.offset = 0
		return
	}
	if info, err := os.Stat(m.transcriptPath(cwd, sid)); err == nil {
		w.offset = info.Size()
	} else {
		w.offset = 0
	}
}

// readRange 读文件的 [off, off+n) 字节段。
func (w *transcriptWatcher) readRange(path string, off, n int64) (string, error) {
	if n <= 0 {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	seg := io.NewSectionReader(f, off, n)
	data, err := io.ReadAll(seg)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// splitTranscriptChunk 把一段新增字节折成完整行（残缺尾行留在 rest，等下次
// 轮询补齐）。空白行丢弃；行尾空白（\r）一并去掉（Windows 写入可能是 \r\n）。
func splitTranscriptChunk(chunk string) (lines []string, rest string) {
	if chunk == "" {
		return nil, ""
	}
	parts := strings.Split(chunk, "\n")
	rest = parts[len(parts)-1] // 最后一段没有换行符：半行
	for _, line := range parts[:len(parts)-1] {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, rest
}

// watchLine 是一行新增字节的判定材料。
type watchLine struct {
	raw      string
	identity string // uuid；行内无 uuid 时退化为整行哈希（跨轮询稳定）
	known    bool   // 判定时身份已在 known 集合（自己子进程的行/已处理过）
}

// classify 是一次轮询的判定与上传：已知身份的行跳过（自己子进程的行、已处
// 理过的行）；未知身份的行先过一段复核宽限（自己事件的 uuid 注册与文件写入
// 同源同刻，宽限挡住“事件还在通道里”的极端时序），仍未注册的按外部行解析
// 上传。判定后全部身份入集合（消费一次语义：文件截断重读时不重复处理）。
func (w *transcriptWatcher) classify(sid string, lines []string, fallback time.Time) {
	if len(lines) == 0 {
		return
	}
	m := w.mgr
	// 第一遍：算身份、查集合（锁内），未知行留作候选（先不注册——注册会让
	// 宽限复核恒为“已知”，复核就失效了）。
	var candidates []watchLine
	m.mu.Lock()
	if w.sess.known == nil {
		// 白盒直连构造的会话可能没带集合：惰性兜底（生产路径 spawnAndRun
		// 已初始化，handleEvent 亦同）。
		w.sess.known = map[string]bool{}
	}
	for _, raw := range lines {
		var head watchLineHead
		if err := json.Unmarshal([]byte(raw), &head); err != nil {
			// 损坏行：不可解析就不可上传，也不占身份——记日志跳过（半行已在
			// 字节层面留到下次；这里的坏行是“整行但不合法 JSON”）。
			m.cfg.Log.Warn("transcript watch skipped corrupt line",
				"row_id", w.sess.rowID, "err", err)
			continue
		}
		if head.Type != "user" && head.Type != "assistant" {
			continue // 内部行（queue-operation/file-history-snapshot/...）不进判定
		}
		// 文件混入其他会话的行（旧窗口在不同会话间切换）：sessionId 对不上
		// 就忽略。空值放行（防御格式漂移——身份判定仍挡住自己子进程的行）。
		if head.SessionID != "" && head.SessionID != sid {
			continue
		}
		identity := watchLineIdentity(raw, head.UUID)
		candidates = append(candidates, watchLine{
			raw:      raw,
			identity: identity,
			known:    w.sess.known[identity],
		})
	}
	m.mu.Unlock()
	var foreign []watchLine
	if len(candidates) > 0 {
		// 复核宽限（锁外）：给“自己事件的 uuid 注册”一个追赶窗口。
		time.Sleep(w.foreignGrace)
		m.mu.Lock()
		for _, line := range candidates {
			if !line.known && w.sess.known[line.identity] {
				line.known = true // 宽限内注册了：是自己子进程的行
			}
			w.sess.known[line.identity] = true // 判定完成：消费一次语义
			if !line.known {
				foreign = append(foreign, line)
			}
		}
		m.mu.Unlock()
	}
	if len(foreign) > 0 {
		w.uploadForeign(foreign, fallback)
	}
}

// watchLineIdentity 计算行的身份键：uuid 优先（自己事件的注册键与之同源）；
// 行内无 uuid 时退化为整行 SHA-256（跨轮询稳定，去重仍成立）。
func watchLineIdentity(raw, uuid string) string {
	if uuid != "" {
		return uuid
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// uploadForeign 把一批外部行按票 20 的解析规则折算上传：只取 user/assistant
// 文本（thinking/内部结构跳过、tool 折摘要，与回填同一套），role 随行、原
// timestamp，逐条带 origin=local_window；首个批次先插一条 role=system 分叉
// 提示（每会话一次），并落一条 watch.foreign_write 审计。
func (w *transcriptWatcher) uploadForeign(lines []watchLine, fallback time.Time) {
	m := w.mgr
	// 复用票 20 的解析器：坏行/空行/非文本内容在解析器内跳过（与回填同一
	// 取舍：解析出错保留已解析部分）。
	joined := make([]string, 0, len(lines))
	for _, line := range lines {
		joined = append(joined, line.raw)
	}
	msgs, parseErr := parseTranscriptMessages(strings.NewReader(strings.Join(joined, "\n")), fallback)
	if parseErr != nil {
		m.cfg.Log.Warn("transcript watch batch truncated", "row_id", w.sess.rowID, "err", parseErr)
	}
	if len(msgs) == 0 {
		return // 没有可上传文本（thinking-only 等）：不出帧
	}
	m.mu.Lock()
	sendNote := !w.notified
	w.notified = true
	noteSeq := int64(0)
	if sendNote {
		m.msgSeqCounter++
		noteSeq = m.msgSeqCounter
	}
	batch := make([]agentserver.IncomingMessage, 0, len(msgs))
	firstAt := ""
	for _, msg := range msgs {
		if firstAt == "" {
			firstAt = uploadTime(msg.CreatedAt)
		}
		m.msgSeqCounter++
		batch = append(batch, agentserver.IncomingMessage{
			Role:        msg.Role,
			ContentType: "text",
			Text:        msg.Text,
			Seq:         m.msgSeqCounter,
			CreatedAt:   uploadTime(msg.CreatedAt),
			Origin:      agentserver.MessageOriginLocalWindow,
		})
	}
	m.mu.Unlock()
	// 分叉提示先行：网页先看到“为什么多出这些消息”，再看到内容。
	if sendNote {
		m.sendAppend(w.sess.rowID, []agentserver.IncomingMessage{{
			Role:        "system",
			ContentType: "text",
			Text:        watchNoteText,
			Seq:         noteSeq,
			CreatedAt:   uploadTime(m.cfg.Clock.Now()),
		}})
	}
	m.sendAppend(w.sess.rowID, batch)
	m.cfg.Audit.Record(AuditEntry{
		Action:       "watch.foreign_write",
		SessionRowID: w.sess.rowID,
		Count:        len(batch),
		FirstAt:      firstAt,
	})
}
