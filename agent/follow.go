// 跟随登记与单写者守卫（票 64，spec 决策 71/73、ADR-0017）：跟随不再跟进
// 程走。这台远程助手名下的每条对话行以（行 ID、cwd、会话键）登记为一条跟
// 随条目，登记来源两处——spawn（新建、续开、分叉、换模型重启）与服务器下
// 发的 `session.follow`（C1）。监视器归条目所有，从登记起到远程助手退出
// 一直轮询（watch.go）；条目还携带单写者守卫（D）的取料：进程存活、最近
// 一次本机窗口写入、挂起观察行数。
package main

import (
	"context"
	"os"
	"time"

	"github.com/google/uuid"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// followSyncQueueSize 是尾部同步的待办队列容量：连接时服务器按行逐帧下发
// session.follow（成百条量级），单 worker 串行消化，队列满即丢（下次重连
// 再发；服务器按 uuid 去重兜底）。
const followSyncQueueSize = 512

// followEntry 是一条对话行的跟随条目。全部字段在 m.mu 内访问：会话循环
// （spawn/init/收尾）、指令通道（守卫）、监视协程（publishPollState、
// uploadForeign）与同步 worker 三方都要碰。
type followEntry struct {
	rowID     string
	claudeSID string
	cwd       string
	// importHistory 是 session.follow 帧带来的“行上没有消息”标记（C1）：
	// 第一次同步不带 origin（等同回填），否则带 origin=local_window。
	importHistory bool
	// known 是 transcript 行身份集合（票 33）：与托管的 managedSession 共
	// 享同一份 map（spawnAndRun 里 sess.known = entry.known），自己子进程
	// 的行 uuid 由 handleEvent 注册，监视器据此区分“自己写的行”与“外部
	// 追加”。
	known map[string]bool
	// w 是本条目的监视器（首个同步完成后由 startWatcherAt 登记；nil = 尚
	// 无，或监视被配置关闭）。同行重开不撤销、不重置。
	w *transcriptWatcher
	// lastProc 是本行最近一次本代理的进程（rebind 的 OS 层存活判定、守卫
	// 的归因材料）。
	lastProc *claudeProcess
	// exitAt 是“条目见过的进程已退出”的首个观测时刻（零值 = 有存活进程
	// 或尚未观测到退出）：退出宽限与直传模式的起点（§0 第 4 条）。
	exitAt time.Time
	// lastPollAt 是监视器最近一拍的轮询时刻（排障观察用）。
	lastPollAt time.Time
	// lastForeignAt 是最近一次本机窗口写入的时刻（行 timestamp，缺失用轮
	// 询时刻）：守卫的“60 秒内有本机窗口行”取料。
	lastForeignAt time.Time
	// pending 是挂起观察中的行数（监视器每拍发布）：守卫的判定材料。
	pending int
	// staleContext 标记“上下文已旧”（守卫 B）：行上有存活进程时检出本机
	// 窗口写入即置位，下一条 idle 消息先过守卫再按票 58 原地重启（取当前
	// model/effort）。spawn 与重启成功时清除。
	staleContext bool
	// notified 标记提示已插过（每条目一次；代理重启后服务端按提示行的固
	// 定 uuid 再去重一次）。
	notified bool
	// unspawned 是 session.follow 带来的“从未起过进程”标记（票 65 的只读跟
	// 随行）：只要本条目还没有见过本代理的进程，新增内容直接上传，不套用退
	// 出宽限与观察期（那是给自己的进程认领尾行用的）。起过进程后自然失效。
	unspawned bool
	// syncing 是“排在同步队列里或正在同步”；synced 是“尾部同步成功过”。
	// 同步没成功的条目（队列满被丢、读取失败）下次收到 session.follow 时补
	// 排——否则它在代理重启前既不同步也没有监视器。
	syncing bool
	synced  bool
}

// handleFollow 处理 session.follow（C1）：只做校验与登记，不回错误帧——
// 校验与 spawn 同一把尺子：行 ID、会话键、cwd 任一为空、cwd 不在允许的文
// 件夹、会话键不是规范 UUID 都不登记（Debug 日志留痕）。帧不是用户指令，
// 不过 remoteGateCode（与 resumable.query 同类，不签名）。重复收到幂等：
// 条目已存在就不重置偏移、不重启监视器；同步成功过的不再同步，没成功过
// 的补排。新建的条目排进单 worker 的同步队列（HandleCommand 在读循环里串
// 行调用，几百帧 follow 各做一次文件读取会把权限回执堵在后面——同步不阻塞
// 读循环）。
func (m *SessionManager) handleFollow(frame agentserver.Frame) {
	if frame.SessionRowID == "" || frame.ClaudeSessionID == "" || frame.Cwd == "" ||
		!m.cwdAllowed(frame.Cwd) || !isCanonicalSessionUUID(frame.ClaudeSessionID) {
		m.cfg.Log.Debug("session.follow rejected: row/sid/cwd invalid",
			"row_id", frame.SessionRowID, "cwd", frame.Cwd)
		return
	}
	entry, _ := m.registerFollow(frame.SessionRowID, frame.ClaudeSessionID, frame.Cwd)
	m.mu.Lock()
	entry.importHistory = frame.ImportHistory
	entry.unspawned = entry.unspawned || (frame.Unspawned && entry.lastProc == nil)
	m.enqueueFollowSyncLocked(entry)
	m.mu.Unlock()
}

// enqueueFollowSyncLocked 把条目排进同步队列：同步成功过或已在队列里/正在
// 同步的不重复排；队列满就不排（条目留在“未同步”，下次收到帧再排）。调用
// 方持 m.mu。
func (m *SessionManager) enqueueFollowSyncLocked(entry *followEntry) {
	if entry.synced || entry.syncing {
		return
	}
	select {
	case m.followSyncs <- entry:
		entry.syncing = true
	default:
		m.cfg.Log.Warn("follow sync queue full, entry not queued",
			"row_id", entry.rowID)
	}
}

// finishFollowSync 记一次尾部同步的结果（同步 worker 与 spawn 路径共用）：
// 不论成败都离开“排队中”；只有成功才记“已同步”。
func (m *SessionManager) finishFollowSync(entry *followEntry, ok bool) {
	m.mu.Lock()
	entry.syncing = false
	entry.synced = entry.synced || ok
	m.mu.Unlock()
}

// isCanonicalSessionUUID 报告会话键是否是规范 UUID 形态（36 字符且能解析）。
// session.follow 的登记只接受它（§0 第 3 条）；spawn 路径沿用 spawn 帧的
// 会话键，不另加校验（既有测试与语义里的会话键不全是 UUID）。
func isCanonicalSessionUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

// registerFollow 登记或返回既有条目（无校验——spawn 路径沿用帧里的会话键；
// session.follow 的校验在 handleFollow）。created 报告是否新建。
func (m *SessionManager) registerFollow(rowID, sid, cwd string) (*followEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.follow[rowID]; ok {
		return entry, false
	}
	entry := &followEntry{
		rowID:     rowID,
		claudeSID: sid,
		cwd:       cwd,
		known:     map[string]bool{},
	}
	m.follow[rowID] = entry
	return entry, true
}

// followWorker 是尾部同步的单 worker（票 64）：出队 → 尾部同步 → 起监视
// 器。串行消化连接时的成百条 session.follow，读循环不被文件读取阻塞。ctx
// 取消（管理器关闭）即退出。
func (m *SessionManager) followWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case entry := <-m.followSyncs:
			m.syncFollowEntry(entry)
		}
	}
}

// syncFollowEntry 消化一条待同步条目：同步尾部（import_history=true 的行上
// 没有消息，同步不带 origin）后起监视器——同步读到的字节偏移就是监视器的
// 起点，两者之间没有盲窗。文件缺失不是错误（行是新建的，监视器从 0 起照
// 常增量）。读取失败则不起监视器、条目不算同步过：从 0 起会把整份记录当
// 成新增，下次收到 session.follow 时补同步。
func (m *SessionManager) syncFollowEntry(entry *followEntry) {
	m.mu.Lock()
	rowID, sid, cwd, importHistory := entry.rowID, entry.claudeSID, entry.cwd, entry.importHistory
	m.mu.Unlock()
	batch, offset, _, err := m.syncTail(rowID, sid, cwd, !importHistory)
	if err != nil {
		m.cfg.Log.Warn("follow tail sync failed", "row_id", rowID, "err", err)
		m.finishFollowSync(entry, false)
		return
	}
	if len(batch) > 0 {
		m.sendAppend(rowID, batch)
	}
	m.finishFollowSync(entry, true)
	m.startWatcherAt(entry, offset)
}

// syncFollowTail 是 spawn 路径的尾部同步（行已有消息的续开）：成功返回监
// 视器起点；读取失败返回 ok=false——不起监视器（理由见 syncFollowEntry），
// 条目保持“未同步”，由之后的 session.follow 补。
func (m *SessionManager) syncFollowTail(entry *followEntry) (offset int64, ok bool) {
	batch, offset, _, err := m.syncTail(entry.rowID, entry.claudeSID, entry.cwd, true)
	if err != nil {
		m.cfg.Log.Warn("tail sync on spawn skipped", "row_id", entry.rowID, "err", err)
		m.finishFollowSync(entry, false)
		return 0, false
	}
	if len(batch) > 0 {
		m.sendAppend(entry.rowID, batch)
	}
	m.finishFollowSync(entry, true)
	return offset, true
}

// awaitRowExit 等本行最近一次本代理的进程真正退出，并记下退出时刻。用在
// “行上没有存活会话”的发话路径上：事件通道可能先于进程退出关闭，这时会话
// 表里已经没有它，不等它退出就续开会同时有两个进程写同一份记录；退出时刻
// 也是守卫 (A) 的归因材料——只靠监视器下一拍来记，结束后一个轮询间隔内再
// 发话会被误判成“写入来路不明”而拒绝。
func (m *SessionManager) awaitRowExit(rowID string) {
	m.mu.Lock()
	entry := m.follow[rowID]
	var proc *claudeProcess
	if entry != nil {
		proc = entry.lastProc
	}
	m.mu.Unlock()
	if proc == nil {
		return
	}
	m.awaitOldExit(proc)
	m.mu.Lock()
	if entry.exitAt.IsZero() {
		entry.exitAt = m.cfg.Clock.Now()
	}
	m.mu.Unlock()
}

// syncBeforeWatch 是 spawn 路径起监视器之前的尾部同步（票 64）：import_history
// 的行（行上没有消息）走回填语义、不带 origin；其余走带 origin=local_window
// 的补齐。成功后从同步读到的字节偏移起监视器（同步与首轮轮询之间没有盲
// 窗）；读取失败不起监视器（从 0 起会把整份记录当成新增），条目留给之后的
// session.follow 补同步。
func (m *SessionManager) syncBeforeWatch(sess *managedSession, entry *followEntry, importHistory bool) {
	var offset int64
	watchable := true
	if importHistory {
		// 读取失败时 backfillHistory 返回 -1。
		offset = m.backfillHistory(sess)
		watchable = offset >= 0
	} else {
		// 行已有消息的续开：补齐断档（服务端按 uuid 去重，不双份）。
		offset, watchable = m.syncFollowTail(entry)
	}
	if watchable {
		m.startWatcherAt(entry, offset)
	}
}

// —— 单写者守卫（票 64 方案 D，§0 第 7 条） ——

// localActivity 是一次“本机窗口可能正在写”判定的全部材料（纯函数入参，
// 便于表驱动钉行为）。
type localActivity struct {
	// entryKnown：跟随条目存在（监视被配置关闭时不存在 → 退回 mtime 规则）。
	entryKnown bool
	// procAlive：行上有存活进程（守卫 B 的取料；rebind 的判定口径）。
	procAlive bool
	// mtime：transcript 最近写入时刻（守卫 A 的取料；文件读不到时零值）。
	mtime time.Time
	// exitAt：条目见过的本代理进程退出时刻（非零才能归因）。
	exitAt time.Time
	// lastForeignAt：最近一次本机窗口行上传的时刻。
	lastForeignAt time.Time
	// pending：挂起观察中的行数。
	pending int
	// pollInterval：监视轮询间隔（归因窗口 “mtime ≤ exitAt + 一个轮询间
	// 隔” 的宽度）。
	pollInterval time.Duration
}

// localActivitySuspected 报告本机窗口可能正在写（§0 第 7 条的精确规则）：
//   - (B) 行上有存活进程：60 秒内有本机窗口行或有挂起观察行即疑似——上下
//     文刚被电脑分叉，不能照旧写给旧进程。
//   - (A) 无存活进程：mtime 在 60 秒内且最近写入不能归因于本代理自己的进
//     程才疑似。归因成立 = 条目存在 ∧ 见过本代理的进程退出（exitAt 非零）
//     ∧ mtime ≤ exitAt + 一个轮询间隔 ∧ 60 秒内没有本机窗口行 ∧ 没有挂起
//     观察行。条目不存在（监视被配置关闭）退回票 22 的 mtime 规则。
func localActivitySuspected(in localActivity, now time.Time) bool {
	if in.procAlive {
		return foreignWriteWithin(in, now) || in.pending > 0
	}
	if in.mtime.IsZero() || now.Sub(in.mtime) >= TakeoverActiveWindow {
		return false
	}
	if !in.entryKnown {
		return true // 条目不存在：退回票面的 mtime 规则
	}
	if in.exitAt.IsZero() {
		return true // 从没见过本代理的进程：写入来路不明，按活跃处理
	}
	if in.mtime.After(in.exitAt.Add(in.pollInterval)) {
		return true // 退出（一个轮询间隔之外）后的写入是电脑上的窗口写的
	}
	return foreignWriteWithin(in, now) || in.pending > 0
}

// foreignWriteWithin 报告 60 秒内有没有本机窗口行。
func foreignWriteWithin(in localActivity, now time.Time) bool {
	return !in.lastForeignAt.IsZero() && now.Sub(in.lastForeignAt) < TakeoverActiveWindow
}

// localActivityFor 汇集一行的判定材料（mtime 由调用方按需 stat 提供）。
func (m *SessionManager) localActivityFor(rowID string, mtime time.Time) localActivity {
	in := localActivity{mtime: mtime, pollInterval: m.cfg.Security.TranscriptWatchInterval}
	m.mu.Lock()
	entry := m.follow[rowID]
	if entry != nil {
		in.entryKnown = true
		in.exitAt = entry.exitAt
		in.lastForeignAt = entry.lastForeignAt
		in.pending = entry.pending
		if entry.lastProc != nil {
			select {
			case <-entry.lastProc.Wait():
			default:
				in.procAlive = true // OS 进程仍在：守卫 B 语义
			}
		}
	}
	m.mu.Unlock()
	return in
}

// autoResumeBlocked 是守卫 (A)（票 64）：message.send 落到没有存活会话的行
// 时，自动续开前先判“本机窗口是否可能正在写”。命中即拒（回
// session_active_locally）——电脑上的窗口还在跑时，在同一份记录上再起一个
// 进程会坏记录（research/cli-capabilities §13.1）。`when_local_active:
// allow` 照旧放行（用户明确接受并发写）；文件读不到不拦（证据拿不到不能
// 锁死正常续开，与接管守卫同一取舍）。
func (m *SessionManager) autoResumeBlocked(frame agentserver.Frame) bool {
	if m.cfg.Security.WhenLocalActive == SecurityLocalAllow {
		return false
	}
	if frame.SessionRowID == "" || frame.Cwd == "" || frame.ClaudeSessionID == "" {
		return false
	}
	info, err := os.Stat(m.transcriptPath(frame.Cwd, frame.ClaudeSessionID))
	if err != nil {
		return false
	}
	return localActivitySuspected(m.localActivityFor(frame.SessionRowID, info.ModTime()), m.cfg.Now())
}

// staleRelaunchBlockedLocked 是守卫 (B) 的拒绝分支（票 64）：行上有存活进
// 程（idle 分支的会话）且 60 秒内有本机窗口行或有挂起观察行——上下文刚被
// 电脑分叉，这条消息不能照旧写给旧进程。命中回 session_active_locally；
// 未命中而条目标了 staleContext 时走原地重启（session_model.go 的 stale
// relaunch）。`when_local_active: allow` 放行（与守卫 A 同一开关语义）。
// 调用方已持 m.mu。
func (m *SessionManager) staleRelaunchBlockedLocked(rowID string) bool {
	if m.cfg.Security.WhenLocalActive == SecurityLocalAllow {
		return false
	}
	entry := m.follow[rowID]
	if entry == nil {
		return false
	}
	in := localActivity{
		entryKnown:    true,
		procAlive:     true, // idle 分支：会话有存活进程
		lastForeignAt: entry.lastForeignAt,
		pending:       entry.pending,
	}
	return localActivitySuspected(in, m.cfg.Now())
}
