// transcript 外部写入监视（票 33，spec 决策 41；票 64 改为跟随条目所有）：
// 接管后本机旧窗口若又被使用，会直接追加写同一份 transcript——这些消息既不
// 上传网页、也不进远程上下文，悄悄分叉。监视器对跟随条目轮询 transcript：
// 发现不属于自己子进程的**外部追加**时，把新行按票 20 的解析规则上传网页
// （role 随行、带 origin=local_window 标注），首个外部批次插一条提示（每条
// 目一次），并落本地审计。方向性限制（文档已写明）：外部行不注入远程 claude
// 上下文（CLI 无法向运行中的交互进程注入），旧窗口也看不到远程消息——本监
// 视只保证“分叉可见、数据不丢”。
//
// 票 64（spec 决策 71）：跟随不再跟进程走。监视器归跟随条目（followEntry）
// 所有，从登记起到远程助手退出一直轮询，进程退出不再是停止点：进程存活期
// 间与退出宽限期内沿用“自己行/外部行”判定（uuid、已发提示、300ms 复核、
// 观察期）；宽限期过后没有进程进入**直传模式**——新增的 user/assistant 行
// 只查已登记身份（截断重读不重复），跳过 uuid 复核、已发提示认领、复核宽
// 限与观察期，直接上传。同行重开不撤销监视器、不重置偏移。
//
// 判定依据（research/cli-capabilities §2 + 2026-12-14 单轮实测）：CLI 的
// stream-json 公共字段带 uuid，且 transcript 行与 stdout 事件共用同一
// uuid——自己子进程产出的行，其 uuid 必然已随事件流经 handleEvent 注册；
// uuid 对不上（或行内无 uuid，退化为整行哈希）的 user/assistant 文本行即
// 外部行。票 38 补口：stdin 来的用户提示不满足“同源同刻”前提——CLI 写
// transcript 用户行的时刻早于 stdout 回放（2026-12-15 实测滞后 3.5~12.3s），
// 滞后窗里该行的 uuid 还没注册，仅凭 uuid 判定会把网页自己发的提示误判成
// 外部写入；故身份未知的 user 行再按内容对照“已发提示”登记表（sentPrompts，
// 见 sentprompt.go）认领一次。票 64：认领已发提示按 m.sessions[rowID] 取
// 当前会话（行收尾删除后由监视器缓存的 lastSess 兜底，退出宽限内的滞后提
// 示行仍能认领）。transcript 私有格式（sessionId/uuid 字段名）按 research
// §13 的立场对待：只读需要的几个字段，不依赖其余结构。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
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
	// watcherExitGrace 是进程退出后的继续判定宽限（票 33）：尾部写入仍按
	// “自己行/外部行”判定浮出；宽限期过后（无进程）进入直传模式（票 64，
	// 进程退出不再是监视的停止点）。
	watcherExitGrace = 2 * time.Minute
)

// watchNoteText 是首个外部批次上传的一条 role=system 提示（票 64 起为中性
// 说法：电脑上的窗口在继续这条对话，网页跟着显示它新写的内容；每条目一
// 次，后续批次只上传行；重复由服务端按固定 uuid 去重兜底）。
const watchNoteText = "电脑上的窗口也在继续这条对话，这里会跟着显示它新写的内容"

// watchNoteUUID 是提示行的固定 uuid（票 64，C2 契约）：服务端按（对话、
// uuid）去重——代理重启后新插的提示不再重复出现。
const watchNoteUUID = "hermes:note:local_window"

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

// transcriptWatcher 是一个跟随条目的 transcript 监视器（票 64：归条目所
// 有，不再挂在会话上）。生命周期：条目首次同步时起（startWatcherAt），
// 一直轮询到管理器关闭（watchCtx 取消）——进程退出不再是停止点。状态只在
// 本协程读写（pollOnce 串行），与条目共享的 entry.known（行身份集合）与
// 条目状态字段都在 m.mu 内访问。
type transcriptWatcher struct {
	mgr   *SessionManager
	entry *followEntry
	// lastSess 是本行最近一次见到的托管会话：已发提示的认领材料。行收尾
	// （finishSession）会把会话从 m.sessions 删除，退出宽限内的滞后提示行
	// 仍要能按内容认领（票 38 的认领不能因行收尾而失效），每拍 rebind 缓存。
	lastSess *managedSession
	// ctx 是本监视器的取消信号（管理器的 watchCtx）。
	ctx context.Context
	// interval 是轮询间隔（security.transcript_watch_interval）；foreignGrace
	// 与 exitGrace 是两个默认值的测试缝。
	interval     time.Duration
	foreignGrace time.Duration
	exitGrace    time.Duration
	// offset 是已消费的字节位置：条目同步完成时的文件大小（同步与首轮轮询
	// 之间没有盲窗，票 64）；文件截断时归零重读（known 集合去重，不会重复
	// 上传）。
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
	// 份复核。只在轮询协程读写（pollOnce 串行），条目的 known 在 m.mu 内
	// 访问。
	pending []watchLine
	// probation 是外部行判定的观察期（票 40）：零值 = 不设观察期（未知行当
	// 场判外部，票 33/38 的既有行为）。取值见 newWatcher（测试缝优先于
	// security 配置）。
	probation time.Duration
	// lastPath 是当前监视目标：分叉续开换新会话键后条目键随之换新，首次见
	// 到新文件时把偏移重置到当时大小（分叉拷贝的存量历史不是外部写入）。
	lastPath string
}

// startWatcherAt 为跟随条目启动 transcript 监视（票 64）：偏移取条目尾部
// 同步读到的字节位置——同步与首轮轮询之间没有盲窗。间隔非正即关闭（配置
// 逃生门；此时条目仍有同步，没有持续监视）。同一行重开不再撤销监视器（归
// 条目所有）；已持有监视器的条目是幂等的空操作。
func (m *SessionManager) startWatcherAt(entry *followEntry, offset int64) {
	interval := m.cfg.Security.TranscriptWatchInterval
	if interval <= 0 {
		return // 监视关闭（配置逃生门；YAML 未写时 loadConfig 已落默认 5s）
	}
	// 锁外构造：newWatcher → resetTarget 要 stat 文件并取 m.mu（不可重入
	// ——持锁构造会把自己吊死）。并发声明的输者把监视器丢弃（未启动）。
	w := m.newWatcher(entry)
	w.interval = interval
	w.offset = offset
	m.mu.Lock()
	if entry.w != nil {
		m.mu.Unlock()
		return // 已有监视器（同行重开/重复登记）：不重启、不重置偏移
	}
	entry.w = w
	m.mu.Unlock()
	go w.run()
}

// newWatcher 构造监视器：偏移由调用方补（startWatcherAt 的同步偏移；白盒
// 直连的测试用 newWatcher + resetTarget 的初始偏移）。观察期取测试缝
// （SessionConfig.WatchForeignProbation）优先、其次 security 配置
// （loadConfig 落默认 15s，测试直连为 0 = 不设观察期）。
func (m *SessionManager) newWatcher(entry *followEntry) *transcriptWatcher {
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
		entry:        entry,
		foreignGrace: grace,
		exitGrace:    exit,
		probation:    probation,
		ctx:          m.watchCtx,
	}
	// 初始目标与偏移：接管前就存在的 transcript 从“现在的大小”起读——
	// 之前的历史不是外部写入（startWatcherAt 会用同步偏移覆盖）。lastPath
	// 随之落定：否则首轮 pollOnce 会把“首次见到路径”当成目标切换再重置一
	// 次——创建到首轮轮询之间（生产默认一个 5s 间隔）写入的行会被当存量跳
	// 过，永不判定（票 33 盲窗）。
	w.resetTarget()
	w.lastPath = w.targetPath()
	return w
}

// targetPath 解析当前监视目标文件路径（cwd 或会话键缺失时返回空串——
// pollOnce 同口径放行）。分叉续开换新会话键时条目键随之换新（handleEvent
// 的 isInit 分支），每次轮询重读条目即可跟上。
func (w *transcriptWatcher) targetPath() string {
	m := w.mgr
	m.mu.Lock()
	cwd, sid := w.entry.cwd, w.entry.claudeSID
	m.mu.Unlock()
	if cwd == "" || sid == "" {
		return ""
	}
	return m.transcriptPath(cwd, sid)
}

// rebind 每拍复核行的进程存活（票 64，§0 第 4 条）：行在会话表里且未退出，
// 或本行最近一次本代理的进程 OS 层面仍未退出（Wait 尚未关闭）都算存活——
// 后者兜住“事件通道先关、进程仍活就进了收尾”的路径。两者都不成立的首个
// 轮询记 exitAt（退出宽限与直传模式的起点）。顺手缓存 lastSess（已发提示
// 的认领材料）。
func (w *transcriptWatcher) rebind() {
	m := w.mgr
	m.mu.Lock()
	sess := m.sessions[w.entry.rowID]
	if sess != nil && sess.state != stateExited {
		w.lastSess = sess
	}
	live := sess != nil && sess.state != stateExited
	proc := w.entry.lastProc
	m.mu.Unlock()
	if !live && proc != nil {
		select {
		case <-proc.Wait():
		default:
			live = true // OS 进程仍活着：不能提前进入“无进程”判定
		}
	}
	now := m.cfg.Clock.Now()
	m.mu.Lock()
	if live {
		w.entry.exitAt = time.Time{}
	} else if w.entry.exitAt.IsZero() {
		w.entry.exitAt = now
	}
	m.mu.Unlock()
}

// directMode 报告直传模式：条目见过的进程已退出（exitAt 非零）且退出宽限
// 已过——此后新增的 user/assistant 行没有“自己子进程”的可能，只查已登记
// 身份即直传。
func (w *transcriptWatcher) directMode() bool {
	m := w.mgr
	m.mu.Lock()
	exitAt := w.entry.exitAt
	// 从未起过进程的只读条目（票 65）：没有进程可认领，不存在“自己进程的
	// 尾行”，从第一拍起就是直传。
	if w.entry.unspawned && w.entry.lastProc == nil {
		m.mu.Unlock()
		return true
	}
	m.mu.Unlock()
	if exitAt.IsZero() {
		return false
	}
	return m.cfg.Clock.Now().Sub(exitAt) >= w.exitGrace
}

// run 是监视主循环（票 64）：首轮延迟在 [0, interval) 内随机错开（连接时
// 成百条目各起监视器，错开首轮峰值）；之后到点轮询一次，一直轮询到 ctx 取
// 消——进程退出（宽限 → 直传模式）不再是停止点。
func (w *transcriptWatcher) run() {
	// 未决的 pending 随监视器停止一并丢弃（票 40）：大概率是自己的行。
	defer w.dropPending()
	tick := time.NewTicker(w.interval)
	defer tick.Stop()
	select {
	case <-w.ctx.Done():
		return
	case <-time.After(time.Duration(rand.Int63n(int64(w.interval)))):
	}
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-tick.C:
			w.pollOnce() // rebind 在 pollOnce 内做（含存活复核与 exitAt）
		}
	}
}

// pollOnce 执行一次轮询：复核行的进程存活（票 64）→ 复核挂起中的行（票
// 40——没有新增字节的轮询也复核）→ 读新增的完整行 → 识别外部行 → 按票 20
// 的规则解析上传。测试直连（不跑轮询协程）。
func (w *transcriptWatcher) pollOnce() {
	m := w.mgr
	// 票 64：每拍复核条目的进程存活并更新 exitAt（run 循环与测试直连共用
	// 本入口）。
	w.rebind()
	// 票 40：复核挂起中的行。每个提前返回的出口都要先把复核结果浮出——
	// 没有新增字节、文件暂不可读、路径切换都不跳过复核。
	foreign := w.settlePending()
	// 条目键可能已随分叉换新：每次轮询重定位目标文件。
	m.mu.Lock()
	cwd, sid := w.entry.cwd, w.entry.claudeSID
	m.mu.Unlock()
	if cwd == "" || sid == "" {
		w.flushForeign(foreign)
		w.publishPollState()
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
		w.publishPollState()
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		// 文件还没出现/暂不可读：下轮再试（新会话首写前不存在是常态）。
		w.flushForeign(foreign)
		w.publishPollState()
		return
	}
	size := info.Size()
	if size == w.offset {
		// 没有新增字节：只浮出 pending 复核结果并发布轮询状态（票 64 守卫
		// 的取料），不读文件。
		w.flushForeign(foreign)
		w.publishPollState()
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
		m.cfg.Log.Warn("transcript watch read failed", "row_id", w.entry.rowID, "path", path, "err", err)
		w.flushForeign(foreign)
		w.publishPollState()
		return
	}
	w.offset += int64(len(newBytes))
	// 票 54：上一轮开始的丢弃模式——只找换行、边丢边扫 uuid；行写完登记
	// 身份，剩下的字节回到正常解析。
	if w.skipping {
		newBytes = w.consumeSkipped(sid, newBytes)
		if len(newBytes) == 0 {
			w.flushForeign(foreign)
			w.publishPollState()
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
				"row_id", w.entry.rowID, "bytes", len(line))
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
			"row_id", w.entry.rowID, "bytes", len(rest))
		w.skipping = true
		w.scan = uuidScanner{}
		rest = nil
	}
	w.partial = rest
	fallback := info.ModTime().UTC()
	w.classify(sid, lines, fallback, foreign, w.directMode())
	// 有新增行的这一拍也要发布挂起行数（守卫 B 的取料），不等下一拍。
	w.publishPollState()
}

// publishPollState 发布一拍的轮询状态到条目（票 64）：lastPollAt 供“条目
// 是否还在轮询”的观察（排障用），pending 供单写者守卫取“挂起观察中的行”
// （§0 第 7 条的判定材料）。调用方是 pollOnce（监视协程串行）。
func (w *transcriptWatcher) publishPollState() {
	m := w.mgr
	now := m.cfg.Clock.Now()
	m.mu.Lock()
	w.entry.lastPollAt = now
	w.entry.pending = len(w.pending)
	m.mu.Unlock()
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
	if w.entry.known == nil {
		w.entry.known = map[string]bool{}
	}
	w.entry.known[uuid] = true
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
	if w.entry.known == nil {
		// 白盒直连构造的条目可能没带集合：与 classify 同一惰性兜底（生产
		// 路径 registerFollow 已初始化）。
		w.entry.known = map[string]bool{}
	}
	now := m.cfg.Clock.Now()
	for _, pl := range w.pending {
		if w.entry.known[pl.identity] {
			continue // 观察期内注册了：自己子进程的行，静默丢弃
		}
		if now.Sub(pl.firstSeen) >= w.probation {
			foreign = append(foreign, watchLine{raw: pl.raw, identity: pl.identity, isUser: pl.isUser})
			w.entry.known[pl.identity] = true
			continue
		}
		kept = append(kept, pl)
	}
	w.pending = kept
	m.mu.Unlock()
	return foreign
}

// flushForeign 把本轮复核浮出的外部行上传（票 40：提前返回的轮询出口也要
// 浮出 pending；无浮出即空操作）。sid 取条目当前键（监视目标文件）。
func (w *transcriptWatcher) flushForeign(foreign []watchLine) {
	if len(foreign) > 0 {
		m := w.mgr
		m.mu.Lock()
		sid := w.entry.claudeSID
		m.mu.Unlock()
		w.uploadForeign(foreign, w.mgr.cfg.Clock.Now(), sid)
	}
}

// dropPending 在监视器停止时丢弃未决的 pending（票 40）：观察期没等来注册
// 就停止（只有管理器关闭会停——票 64 起进程退出不再是停止点），判定没有
// 结论——大概率是自己的行，留一条调试日志。刻意取舍：多数 pending 是自己
// 的行，宁可不浮出也不为它们插提示（那正是票 40 要消除的误报）。
func (w *transcriptWatcher) dropPending() {
	if len(w.pending) == 0 {
		return
	}
	w.mgr.cfg.Log.Debug("transcript watch dropped unsettled pending lines",
		"row_id", w.entry.rowID, "count", len(w.pending))
	w.pending = nil
}

// resetTarget 重置到当前目标的现状：偏移取当前文件大小（读不到按 0——新会
// 话的文件还没创建，此后的全部写入都按增量处理）。
func (w *transcriptWatcher) resetTarget() {
	w.partial = nil
	m := w.mgr
	m.mu.Lock()
	cwd, sid := w.entry.cwd, w.entry.claudeSID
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

// classify 是一次轮询的判定与上传：已知身份的行跳过；未知身份的行先过复核
// 宽限（挡“事件还在通道里”的抖动），仍未注册的 user 行再按内容对照“已发
// 提示”认领一次（票 38）；仍对不上的行进 pending 观察（票 40，观察期内注
// 册即静默、滞留超期判外部），零值观察期保持当场判外部。判定完成的行身份入
// 集合（消费一次：截断重读不重复）；挂起中的行身份不入集合。settled 是本轮
// 复核浮出的 pending 行，与本轮新增同批上传。
//
// 票 64：direct（宽限已过且无进程）走直传——只查已登记身份（截断重读不重
// 复上传），跳过复核宽限、已发提示认领与观察期；内部行、sessionId 不符、
// 合成行的跳过与身份登记规则不变。
func (w *transcriptWatcher) classify(sid string, lines [][]byte, fallback time.Time, settled []watchLine, direct bool) {
	foreign := append([]watchLine(nil), settled...) // 票 40：pending 浮出与本轮新增同批上传
	if len(lines) == 0 {
		// 本轮没有新增完整行：pending 复核的浮出照常上传（票 40）。
		if len(foreign) > 0 {
			w.uploadForeign(foreign, fallback, sid)
		}
		return
	}
	m := w.mgr
	// 第一遍（锁内）：算身份、查集合。直传模式在遍历里直接登记与浮出；普
	// 通模式把未知行留作候选（先不注册——注册会让宽限复核恒为“已知”，复
	// 核就失效了）。
	var candidates []watchLine
	m.mu.Lock()
	if w.entry.known == nil {
		// 白盒直连构造的条目可能没带集合：惰性兜底（生产路径 registerFollow
		// 已初始化）。
		w.entry.known = map[string]bool{}
	}
	for _, raw := range lines {
		var head watchLineHead
		if err := json.Unmarshal(raw, &head); err != nil {
			// 损坏行：不可解析就不可上传，也不占身份——记日志跳过（半行已在
			// 字节层面留到下次；这里的坏行是“整行但不合法 JSON”）。
			m.cfg.Log.Warn("transcript watch skipped corrupt line",
				"row_id", w.entry.rowID, "err", err)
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
		if direct {
			// 直传：已登记的行跳过（截断重读不重复），未知的当场浮出并登记。
			// 与同步尾部同一口径：正文恰为打断标记的 user 行不上传。
			if !isInterruptMarkerUserLine(raw) && !w.entry.known[identity] {
				w.entry.known[identity] = true
				foreign = append(foreign, watchLine{
					raw:      raw,
					identity: identity,
					isUser:   head.Type == "user",
				})
			}
			continue
		}
		candidates = append(candidates, watchLine{
			raw:      raw,
			identity: identity,
			isUser:   head.Type == "user",
			known:    w.entry.known[identity],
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
			if !line.known && w.entry.known[line.identity] {
				line.known = true // 宽限内注册了：是自己子进程的行
			}
			// 票 38：身份未知且文本与某条未消费“已发提示”相同的 user 行是自己
			// 刚发出的提示（transcript 行先于 stdout 回放落盘）：消费一次、
			// 登记身份、不上传。认领会话按 m.sessions[rowID] 取当前会话（票
			// 64：行收尾删除后由 lastSess 兜底）。匹配在锁内。
			if !line.known && line.isUser && len(texts[i]) > 0 {
				if sess := w.claimSessionLocked(); sess != nil &&
					m.takeSentPromptLocked(sess, texts[i]) {
					line.known = true
				}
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
			w.entry.known[line.identity] = true // 判定完成：消费一次语义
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

// claimSessionLocked 取已发提示认领用的会话：优先 m.sessions[rowID] 的当前
// 会话，行收尾删除后回退 lastSess（退出宽限内的滞后提示行仍要认领，票 38
// 的语义不因条目化而失效）。调用方已持 m.mu。
func (w *transcriptWatcher) claimSessionLocked() *managedSession {
	if sess := w.mgr.sessions[w.entry.rowID]; sess != nil {
		return sess
	}
	return w.lastSess
}

// uploadForeign 把一批外部行按票 20 的解析规则折算上传：role 随行、原
// timestamp，逐条带 origin=local_window 与 `<行uuid>#N` 幂等键（票 64：直
// 传与同步尾部可能在重启前后重叠，没有 uuid 就去不了重）；首个批次先插一条
// role=system 提示（中性说法、固定 uuid，每条目一次），落一条
// watch.foreign_write 审计；更新条目 lastForeignAt（守卫取料）与
// staleContext（行上有存活进程 = 远程上下文已旧）。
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
		m.cfg.Log.Warn("transcript watch batch truncated", "row_id", w.entry.rowID, "err", parseErr)
	}
	if len(msgs) == 0 {
		return // 没有可上传内容（thinking-only 等）：不出帧
	}
	// 批内最后的行时刻（transcriptMessage 带 fallback 落底——缺失时间戳的
	// 行已经继承了 fallback：轮询时刻或文件 mtime）。
	lastAt := msgs[len(msgs)-1].CreatedAt
	m.mu.Lock()
	sendNote := !w.entry.notified
	w.entry.notified = true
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
			UUID:        msg.UUID,
		})
	}
	// 票 64 条目状态：最近一次本机窗口写入的时刻；行上有存活进程（会话表
	// 里未退出，或本行进程 OS 层面未退出——与 rebind 同一判定）时远程上下
	// 文已旧，下一条 idle 消息按守卫 (B) 重开。
	w.entry.lastForeignAt = lastAt
	if sess := m.sessions[w.entry.rowID]; sess != nil && sess.state != stateExited {
		w.entry.staleContext = true
	} else if proc := w.entry.lastProc; proc != nil {
		select {
		case <-proc.Wait():
		default:
			w.entry.staleContext = true
		}
	}
	m.mu.Unlock()
	// 提示先行：网页先看到“为什么多出这些消息”，再看到内容。
	if sendNote {
		m.sendAppend(w.entry.rowID, []agentserver.IncomingMessage{{
			Role:        "system",
			ContentType: "text",
			Text:        watchNoteText,
			Seq:         noteSeq,
			CreatedAt:   uploadTime(m.cfg.Clock.Now()),
			UUID:        watchNoteUUID,
		}})
	}
	m.sendAppend(w.entry.rowID, batch)
	m.cfg.Audit.Record(AuditEntry{
		Action:       "watch.foreign_write",
		SessionRowID: w.entry.rowID,
		Count:        len(batch),
		FirstAt:      firstAt,
	})
}
