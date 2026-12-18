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
// 外部行。票 38 补口：stdin 来的用户提示不满足“同源同刻”前提——CLI 写
// transcript 用户行的时刻早于 stdout 回放（2026-12-15 实测滞后 3.5~12.3s），
// 滞后窗里该行的 uuid 还没注册，仅凭 uuid 判定会把网页自己发的提示误判成
// 外部写入；故身份未知的 user 行再按内容对照“已发提示”登记表（sentPrompts，
// 见 sentprompt.go）认领一次，认领即消费。transcript 私有格式（sessionId/uuid
// 字段名）按 research §13 的立场对待：只读需要的几个字段，不依赖其余结构。
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
	// 行若 uuid 判定时尚未注册，先等这一小段再复核一次——工具结果/助手行/
	// 打断标记行的 stdout 事件与 transcript 写入同刻，宽限内的复核把“事件
	// 还在通道里排队”的极端时序挡在误报之外；stdin 来的用户提示滞后可达数
	// 秒（票 38），不靠宽限、靠已发提示的按内容认领。
	watcherForeignGrace = 300 * time.Millisecond
	// watcherExitGrace 是进程退出后的继续监视宽限（票 33）：尾部写入（CLI
	// 退出前最后几行、或旧窗口在退出时刻附近的追加）仍要浮出。默认 2 分钟。
	watcherExitGrace = 2 * time.Minute
)

// watchNoteText 是首个外部批次上传的一条 role=system 分叉提示（文本契约只
// 增不改；每会话一次，后续批次只上传行）。
const watchNoteText = "检测到本机窗口在此对话被接管后仍有写入（已同步到网页）；请勿再用旧窗口继续此对话，以免两边分叉"

// 轮询的读取边界（防炸）：单次轮询最多读 8MB（余下留到下一轮），半行缓冲
// 上限与票 54 的单行上限一致（72MiB——一张上限原图的单行，滞留是暂时的，
// 行写完即整行解析）。仍超限的行进入丢弃模式：只找换行、边丢边扫 uuid，
// 行写完登记身份，绝不把残缺行当新行解析。
const (
	maxWatchReadBytes    = 8 << 20
	maxWatchPartialBytes = maxTranscriptLineBytes
)

// watchPartialCap 是 pollOnce 用的半行缓冲上限（票 54 的测试缝：生产取
// maxWatchPartialBytes；测试收窄跑超限丢弃用例）。
var watchPartialCap = maxWatchPartialBytes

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
	// partial 是半行缓冲：无换行符的残缺尾行留到下次轮询补齐后整行处理；
	// 上限 maxWatchPartialBytes（超限转入丢弃模式：只找换行，边丢边扫
	// uuid——票 54 起图片单行可达 66MiB，滞留是暂时的）。
	partial []byte
	// skipping 标记“正在丢弃一条超过 maxWatchPartialBytes 的行”（票 54）：
	// 置位后每轮只找换行符、丢弃字节并扫描 uuid，行写完登记身份、恢复正
	// 常解析；残缺行绝不当作新行去解析。scan 是丢弃期的 uuid 扫描器。
	skipping bool
	scan     uuidScanner
	// pending 是挂起观察中的行（票 40，spec 决策 48）：身份未知、也没被
	// “已发提示”认领的行不再当场判外部——观察期内 stdout 事件把 uuid 注册
	// 进 known 即静默丢弃（自己子进程的行），滞留超过观察期仍未注册才判外
	// 部浮出。pending 独立于文件：路径切换（分叉）与截断都不碰它，只按身
	// 份复核。只在轮询协程读写（pollOnce 串行），与会话共享的 known 在
	// m.mu 内访问。
	pending []watchLine
	// probation 是外部行判定的观察期（票 40）：零值 = 不设观察期（未知行当
	// 场判外部，票 33/38 的既有行为）。取值见 newWatcher（测试缝优先于
	// security 配置）。
	probation time.Duration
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
// 起），留着只会造成同一外部行的重复上传。票 40 复核（刻意取舍）：撤销同
// 时丢弃旧监视器挂起中的行（至多一个观察期 + 一个轮询间隔之旧），新监视器
// 的偏移又从当前大小起——重开前那一线窗口里的真实外部写入将不在网页浮出
// （本机 transcript 仍留有它）。多数 pending 是自己的行，冲着“不误报分叉”
// 的目标（票 40 存在的理由），这里刻意偏向不浮出。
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
// 间隔由 startWatch 补齐（0 = 测试直连 pollOnce）；观察期取测试缝
// （SessionConfig.WatchForeignProbation）优先、其次 security 配置
// （loadConfig 落默认 15s，测试直连为 0 = 不设观察期）。
func (m *SessionManager) newWatcher(sess *managedSession) *transcriptWatcher {
	grace := m.cfg.WatchForeignGrace
	if grace <= 0 {
		grace = watcherForeignGrace
	}
	exit := m.cfg.WatchExitGrace
	if exit <= 0 {
		exit = watcherExitGrace
	}
	probation := m.cfg.WatchForeignProbation
	if probation <= 0 {
		probation = m.cfg.Security.TranscriptWatchProbation
	}
	w := &transcriptWatcher{
		mgr:          m,
		sess:         sess,
		foreignGrace: grace,
		exitGrace:    exit,
		probation:    probation,
	}
	// 初始目标与偏移：接管前就存在的 transcript 从“现在的大小”起读——
	// 之前的历史不是外部写入。lastPath 随之落定：否则首轮 pollOnce 会把
	// “首次见到路径”当成目标切换再重置一次——创建到首轮轮询之间（生产
	// 默认一个 5s 间隔）写入的行会被当存量跳过，永不判定（票 33 盲窗）。
	w.resetTarget()
	w.lastPath = w.targetPath()
	return w
}

// targetPath 解析当前监视目标文件路径（cwd 或会话键缺失时返回空串——
// pollOnce 同口径放行）。
func (w *transcriptWatcher) targetPath() string {
	m := w.mgr
	m.mu.Lock()
	cwd, sid := w.sess.cwd, w.sess.claudeSID
	m.mu.Unlock()
	if cwd == "" || sid == "" {
		return ""
	}
	return m.transcriptPath(cwd, sid)
}

// run 是监视主循环：到点轮询一次；进程退出后进入宽限（尾部写入仍浮出），
// 宽限到点或 ctx 取消即停。
func (w *transcriptWatcher) run() {
	// 未决的 pending 随监视器停止一并丢弃（票 40）：大概率是自己的行（观察
	// 期内没等来注册就没有结论），调试日志留痕。
	defer w.dropPending()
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
				// 票 40 复核：宽限到点时若仍有挂起观察的行，继续轮询到判定完
				// 毕为止——到点即停会把宽限最后一个观察期里首次见到的行丢掉
				// 不判（票 33“尾部写入仍浮出”的回归）。settle 受观察期约束，
				// 多等有时界（至多一个观察期 + 一个轮询间隔）；pending 清空
				// 才停。
				if len(w.pending) == 0 {
					return // 宽限到点：尾部写入的窗口结束
				}
			}
		}
	}
}

// pollOnce 执行一次轮询：复核挂起中的行（票 40——没有新增字节的轮询也复
// 核）→ 读新增的完整行 → 识别外部行 → 按票 20 的规则解析上传。测试直连
// （不跑轮询协程）。
func (w *transcriptWatcher) pollOnce() {
	m := w.mgr
	// 票 40：复核挂起中的行。每个提前返回的出口都要先把复核结果浮出——
	// 没有新增字节、文件暂不可读、路径切换都不跳过复核。
	foreign := w.settlePending()
	// 会话键可能已随分叉换新：每次轮询重定位目标文件。
	m.mu.Lock()
	cwd, sid := w.sess.cwd, w.sess.claudeSID
	m.mu.Unlock()
	if cwd == "" || sid == "" {
		w.flushForeign(foreign)
		return
	}
	path := m.transcriptPath(cwd, sid)
	if path != w.lastPath {
		// 目标切换（分叉）：首次见到新文件，偏移重置到当前大小——存量（分
		// 叉拷贝的历史）不是外部写入。pending 独立于文件：不随路径切换丢弃
		// 或误判（票 40，只按身份复核）。
		w.lastPath = path
		w.resetTarget()
		w.flushForeign(foreign)
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		// 文件还没出现/暂不可读：下轮再试（新会话首写前不存在是常态）。
		w.flushForeign(foreign)
		return
	}
	size := info.Size()
	if size == w.offset {
		w.flushForeign(foreign)
		return
	}
	if size < w.offset {
		w.offset = 0 // 截断/重建：从头重读；known 集合保证不重复上传
		w.partial = nil
		w.skipping = false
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
		w.flushForeign(foreign)
		return
	}
	w.offset += int64(len(newBytes))
	// 票 54：上一轮开始的丢弃模式——只找换行、边丢边扫 uuid；行写完登记
	// 身份，剩下的字节回到正常解析。
	if w.skipping {
		newBytes = w.consumeSkipped(sid, newBytes)
		if len(newBytes) == 0 {
			w.flushForeign(foreign)
			return
		}
	}
	lines, rest := splitTranscriptChunk(append(w.partial, newBytes...))
	// 字节记账：本轮读到的文件字节全部计入已消费——半行尾也在这批字节里，
	// 只是挪进 partial 缓冲等补齐，下一轮从新的 offset 续读，不会重读重拼。
	// 票 54：整行就超过上限的行同样丢弃（监视器不产截断消息——本机窗口写
	// 入的超长行按票 54 待决问题 9 的口径只丢记日志），uuid 照样登记。
	kept := lines[:0]
	for _, line := range lines {
		if len(line) > watchPartialCap {
			m.cfg.Log.Warn("transcript watch skipped oversized line",
				"row_id", w.sess.rowID, "bytes", len(line))
			sc := uuidScanner{}
			sc.feed(line)
			w.registerSkippedUUID(sid, sc.value)
			continue
		}
		kept = append(kept, line)
	}
	lines = kept
	if len(rest) > watchPartialCap {
		// 半行缓冲超限（单行超过上限）：转入丢弃模式——只找换行符、丢弃
		// 字节并扫描 uuid（行写完登记身份，绝不误判成本机窗口写入或外来
		// 行），记一次 Warn。
		m.cfg.Log.Warn("transcript watch skipping oversized line",
			"row_id", w.sess.rowID, "bytes", len(rest))
		w.skipping = true
		w.scan = uuidScanner{}
		rest = nil
	}
	w.partial = rest
	fallback := info.ModTime().UTC()
	w.classify(sid, lines, fallback, foreign)
}

// consumeSkipped 在丢弃模式里消化一轮新字节：找换行符，行写完即登记 uuid
// 并退出丢弃模式，返回换行之后的剩余字节（正常解析）；没有换行返回空。
func (w *transcriptWatcher) consumeSkipped(sid string, chunk []byte) []byte {
	idx := bytes.IndexByte(chunk, '\n')
	if idx < 0 {
		w.scan.feed(chunk)
		return nil
	}
	w.scan.feed(chunk[:idx])
	w.registerSkippedUUID(sid, w.scan.value)
	w.skipping = false
	w.scan = uuidScanner{}
	return chunk[idx+1:]
}

// registerSkippedUUID 把丢弃的超限行 uuid 登记进 known 集合（自己子进程的
// 行因此不被误判，外来行也不产生消息——超限行不进对话时间线）；空 uuid
// 跳过。
func (w *transcriptWatcher) registerSkippedUUID(_ string, uuid string) {
	if uuid == "" {
		return
	}
	m := w.mgr
	m.mu.Lock()
	if w.sess.known == nil {
		w.sess.known = map[string]bool{}
	}
	w.sess.known[uuid] = true
	m.mu.Unlock()
}

// settlePending 复核挂起中的行（票 40，spec 决策 48）：uuid 已进 known 的
// 是自己子进程的行，静默丢弃；滞留超过观察期仍未注册的判外部（按 firstSeen
// = transcript 顺序浮出），判定完成即注册身份（消费一次语义：截断重读不重
// 复上传）；仍未知且未到期的继续挂起。pending 独立于文件——路径切换与截断
// 都不碰它（只按身份复核）。每次轮询都会走到（pollOnce 串行调用）。
func (w *transcriptWatcher) settlePending() []watchLine {
	if len(w.pending) == 0 {
		return nil
	}
	m := w.mgr
	var foreign []watchLine
	var kept []watchLine
	m.mu.Lock()
	if w.sess.known == nil {
		// 白盒直连构造的会话可能没带集合：与 classify 同一惰性兜底（生产
		// 路径 spawnAndRun 与 handleEvent 均已初始化）。
		w.sess.known = map[string]bool{}
	}
	now := m.cfg.Clock.Now()
	for _, pl := range w.pending {
		if w.sess.known[pl.identity] {
			continue // 观察期内注册了：自己子进程的行，静默丢弃
		}
		if now.Sub(pl.firstSeen) >= w.probation {
			foreign = append(foreign, watchLine{raw: pl.raw, identity: pl.identity, isUser: pl.isUser})
			w.sess.known[pl.identity] = true
			continue
		}
		kept = append(kept, pl)
	}
	w.pending = kept
	m.mu.Unlock()
	return foreign
}

// flushForeign 把本轮复核浮出的外部行上传（票 40：提前返回的轮询出口也要
// 浮出 pending；无浮出即空操作）。sid 取会话当前键（监视目标文件）。
func (w *transcriptWatcher) flushForeign(foreign []watchLine) {
	if len(foreign) > 0 {
		m := w.mgr
		m.mu.Lock()
		sid := w.sess.claudeSID
		m.mu.Unlock()
		w.uploadForeign(foreign, w.mgr.cfg.Clock.Now(), sid)
	}
}

// dropPending 在监视器停止时丢弃未决的 pending（票 40）：观察期没等来注册
// 就停止（ctx 取消、退出宽限到点、同行重开撤销），判定没有结论——大概率
// 是自己的行，留一条调试日志。刻意取舍：多数 pending 是自己的行，宁可不浮
// 出也不为它们插分叉提示（那正是票 40 要消除的误报）；同行重开时新监视器
// 偏移从当前大小起，重开前窗口里的真实外部写入选择不在网页浮出（本机
// transcript 仍留有它）。
func (w *transcriptWatcher) dropPending() {
	if len(w.pending) == 0 {
		return
	}
	w.mgr.cfg.Log.Debug("transcript watch dropped unsettled pending lines",
		"row_id", w.sess.rowID, "count", len(w.pending))
	w.pending = nil
}

// resetTarget 重置到当前目标的现状：偏移取当前文件大小（读不到按 0——新会
// 话的文件还没创建，此后的全部写入都按增量处理）。
func (w *transcriptWatcher) resetTarget() {
	w.partial = nil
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
func (w *transcriptWatcher) readRange(path string, off, n int64) ([]byte, error) {
	if n <= 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open transcript for watch: %w", err)
	}
	defer f.Close()
	seg := io.NewSectionReader(f, off, n)
	data, err := io.ReadAll(seg)
	if err != nil {
		return nil, fmt.Errorf("read transcript range for watch: %w", err)
	}
	return data, nil
}

// splitTranscriptChunk 把一段新增字节折成完整行（残缺尾行留在 rest，等下次
// 轮询补齐）。空白行丢弃；行尾空白（\r）一并去掉（Windows 写入可能是 \r\n）。
func splitTranscriptChunk(chunk []byte) (lines [][]byte, rest []byte) {
	if len(chunk) == 0 {
		return nil, nil
	}
	parts := bytes.Split(chunk, []byte("\n"))
	rest = parts[len(parts)-1] // 最后一段没有换行符：半行
	for _, line := range parts[:len(parts)-1] {
		line = bytes.TrimSpace(line)
		if len(line) != 0 {
			lines = append(lines, line)
		}
	}
	return lines, rest
}

// watchLine 是一行新增字节的判定材料。raw 持整行字节（票 54 起可达 66MiB
// ——仅在外部行上传与身份判定时短暂存在）。
type watchLine struct {
	raw      []byte
	identity string // uuid；行内无 uuid 时退化为整行哈希（跨轮询稳定）
	isUser   bool   // user 行：文本可对“已发提示”匹配（票 38）
	known    bool   // 判定时身份已在 known 集合（自己子进程的行/已处理过）
	// firstSeen 是 pending 行的首次见到时刻（票 40 的观察期起点）；非
	// pending 用途（classify 的新行）恒为零值。
	firstSeen time.Time
}

// classify 是一次轮询的判定与上传：已知身份的行跳过（自己子进程的行、已处
// 理过的行）；未知身份的行先过一段复核宽限（同步行的 stdout 事件与文件写
// 入同刻，宽限挡住“事件还在通道里”的抖动），仍未注册的 user 行再按内容对
// 照“已发提示”认领一次（票 38——stdin 提示的 transcript 行先于 stdout 回
// 放落盘）。仍对不上的行进入 pending 观察（票 40，spec 决策 48——观察期内
// stdout 事件注册身份即静默，滞留超过观察期仍未注册才判外部），零值观察期
// 保持当场判外部（既有行为）。判定完成的行身份入集合（消费一次语义：文件
// 截断重读时不重复处理）；挂起中的行身份不入集合（自己的 stdout 事件晚到
// 时仍能被看到）。settled 是本轮复核浮出的 pending 行，与本轮新增的外部行
// 同批上传（transcript/firstSeen 顺序）。
func (w *transcriptWatcher) classify(sid string, lines [][]byte, fallback time.Time, settled []watchLine) {
	foreign := append([]watchLine(nil), settled...) // 票 40：pending 浮出与本轮新增同批上传
	if len(lines) == 0 {
		// 本轮没有新增完整行：pending 复核的浮出照常上传（票 40）。
		if len(foreign) > 0 {
			w.uploadForeign(foreign, fallback, sid)
		}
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
		if err := json.Unmarshal(raw, &head); err != nil {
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
		// 票 40 复核：CLI 只写 transcript、从不上 stdout 的合成行直接跳过
		// （WHY 见 transcriptOnlyAssistantTexts）——它进不了任何判定：不判外
		// 部、不挂观察、身份不登记（永远不会有事件来注册它）。
		if head.Type == "assistant" && isTranscriptOnlyAssistantLine(raw) {
			continue
		}
		identity := watchLineIdentity(raw, head.UUID)
		candidates = append(candidates, watchLine{
			raw:      raw,
			identity: identity,
			isUser:   head.Type == "user",
			known:    w.sess.known[identity],
		})
	}
	m.mu.Unlock()
	if len(candidates) > 0 {
		// 复核宽限（锁外）：给“自己事件的 uuid 注册”一个追赶窗口。
		time.Sleep(w.foreignGrace)
		// 票 38（spec 决策 46）：未知 user 行的文本材料先在锁外备好——与上
		// 传同一套解析器（票 20），监视器的“已发提示”匹配与外部行上传看
		// 的是同一个文本视图，两处解析漂移会让认领失真。只为身份未知的行
		// 解析（已知行走 uuid 判定，解析是白费）。
		texts := make([][]string, len(candidates))
		for i, line := range candidates {
			if line.isUser && !line.known {
				texts[i] = transcriptUserTexts(line.raw)
			}
		}
		m.mu.Lock()
		now := m.cfg.Clock.Now()
		for i, line := range candidates {
			if !line.known && w.sess.known[line.identity] {
				line.known = true // 宽限内注册了：是自己子进程的行
			}
			// 票 38：身份未知且文本与某条未消费“已发提示”相同的 user 行，
			// 是自己刚发出的提示（transcript 行先于 stdout 回放落盘，滞后可
			// 达十余秒——轮询落进滞后窗时按内容认领）：消费该条（消费一次
			// 语义）、登记身份、不上传。匹配在锁内：条目是 m.mu 内的会话状态。
			if !line.known && line.isUser &&
				len(texts[i]) > 0 && m.takeSentPromptLocked(w.sess, texts[i]) {
				line.known = true
			}
			// 票 40：仍对不上的行不再当场判外部——挂起观察，等后续轮询复核
			// （settlePending）；身份不入集合（自己的 stdout 事件晚到时仍能
			// 注册，复核据此判 own），也不进 foreign。同一行截断重读不重复挂
			// 起（按身份去重）；零值观察期保持当场判外部（既有行为，票 33/38
			// 的用例不感知本票）。
			if !line.known && w.probation > 0 {
				dup := false
				for _, pl := range w.pending {
					if pl.identity == line.identity {
						dup = true
						break
					}
				}
				if !dup {
					w.pending = append(w.pending, watchLine{
						raw:       line.raw,
						identity:  line.identity,
						isUser:    line.isUser,
						firstSeen: now,
					})
				}
				continue
			}
			w.sess.known[line.identity] = true // 判定完成：消费一次语义
			if !line.known {
				foreign = append(foreign, line)
			}
		}
		m.mu.Unlock()
	}
	if len(foreign) > 0 {
		w.uploadForeign(foreign, fallback, sid)
	}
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

// uploadForeign 把一批外部行按票 20 的解析规则折算上传：只取 user/assistant
// 文本与图片占位（thinking/内部结构跳过、tool 折摘要，与回填同一套），role
// 随行、原 timestamp，逐条带 origin=local_window（图片占位同样标注本机窗口
// 来源）；首个批次先插一条 role=system 分叉提示（每会话一次），并落一条
// watch.foreign_write 审计。sid 是本次轮询的目标文件键（占位定位材料）。
func (w *transcriptWatcher) uploadForeign(lines []watchLine, fallback time.Time, sid string) {
	m := w.mgr
	// 复用票 20 的解析器：坏行/空行/非文本内容在解析器内跳过（与回填同一
	// 取舍：解析出错保留已解析部分）。
	joined := make([][]byte, 0, len(lines))
	for _, line := range lines {
		joined = append(joined, line.raw)
	}
	msgs, parseErr := parseTranscriptMessages(bytes.NewReader(bytes.Join(joined, []byte("\n"))), fallback, sid)
	if parseErr != nil {
		m.cfg.Log.Warn("transcript watch batch truncated", "row_id", w.sess.rowID, "err", parseErr)
	}
	if len(msgs) == 0 {
		return // 没有可上传内容（thinking-only 等）：不出帧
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
			ContentType: msg.ContentType,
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
