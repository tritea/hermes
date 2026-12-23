// 会话管理（票 02）：白名单校验、并发上限、指令分发与每会话的生命周期
// 循环。一个会话一个 claude 子进程（spec 3 决策 9）；以 result 为轮边界
// 串行化 message.send（spec 3 决策 5）：运行中直写 stdin（steering，CLI
// 原生语义），spawning 窗口内排队，result 后放行。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/pkg/clock"
	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// Upstream 是代理到服务器的下发通道（client.go 实现）。
type Upstream interface {
	Send(frame agentserver.Frame) error
}

// SessionConfig 是会话管理的构造参数。
type SessionConfig struct {
	Folders     []string // 白名单目录（本地权威，spec 3 决策 6）
	MaxSessions int      // 并发会话上限（默认 3）
	ClaudePath  string   // claude 可执行文件
	Upstream    Upstream // 帧下发
	Clock       clock.Clock
	Log         *slog.Logger
	// ProjectsRoot 是 ~/.claude/projects 的根（票 05b 的 transcript 扫描）：
	// 空值时用当前用户的 HOME；测试注入 t.TempDir，绝不读写真实 HOME。
	ProjectsRoot string
	// DeltaFlush 是增量合帧窗口（票 07）：0 用 DefaultDeltaFlush（200ms），
	// 负数禁用定时冲刷（只靠事件边界）——测试用。
	DeltaFlush time.Duration
	// Now 是接管的 transcript 活跃守卫取“现在”用的时钟（票 22）：生产留
	// 空（NewSessionManager 回 time.Now），测试注入固定时刻——60 秒窗口
	// 两侧的用例不靠真实等待。与 Clock 分立：守卫是取一次现在时刻的纯读，
	// 用不到 Clock 的计时器能力。
	Now func() time.Time
	// WatchForeignGrace 是 transcript 监视的外部判定复核宽限（票 33 的测试
	// 缝）：生产留空用默认 300ms；测试收窄到毫秒级。零值语义由 newWatcher
	// 统一落默认，配置面（security.*）不暴露。
	WatchForeignGrace time.Duration
	// WatchExitGrace 是 transcript 监视的进程退出宽限（票 33 的测试缝）：
	// 生产留空用默认 2 分钟；测试收窄。
	WatchExitGrace time.Duration
	// WatchForeignProbation 是 transcript 监视的外部判定观察期（票 40 的测
	// 试缝）：生产留空用 security.transcript_watch_probation（loadConfig 落
	// 默认 15s）；测试收窄到毫秒级。两处都为零 = 不设观察期（未知行当场判
	// 外部，票 33/38 的既有行为）。
	WatchForeignProbation time.Duration
	// BackfillLimit 是历史回填的条数上限（票 49 的测试缝，spec 决策 55）：
	// 零值用 defaultBackfillLimit；取 transcript 尾部（最近的对话）。
	BackfillLimit int
	// ExitDrain 是进程退出后尾部事件排空的等待上限（票 49 的测试缝）：零值
	// 用 DefaultExitDrain（2s）；负数 = 不等待（只取已缓冲事件）。上限防的
	// 是 claude 派生的后台进程占着 stdout 管道写端导致 EOF 迟迟不来。
	ExitDrain time.Duration
	// SentPromptTTL 是已发提示条目的保留时长（票 38 的测试缝）：生产留空
	// 用默认 30 分钟；测试收窄到毫秒级。零值语义由 pruneSentPromptsLocked
	// 统一落默认，配置面（security.*）不暴露。
	SentPromptTTL time.Duration
	// ImageHourlyLimit 是取图滑动窗口上限的测试缝（票 54）：零值用
	// imageFetchHourlyLimit（600/h），负数不限——生产不暴露配置面。
	ImageHourlyLimit int
	// RelaunchExitGrace 是“切换模型时等旧进程退出”的上限（票 58 的测试缝）：
	// 零值用 DefaultRelaunchExitGrace（10 秒）；到点 Kill 再继续。
	RelaunchExitGrace time.Duration
	// IdleExit 是一轮 result 后空闲退场的时限（票 75）：0 = 关闭该功能（保
	// 持常驻）——零值语义留给直连构造 SessionConfig 的测试；生产由
	// loadConfig 落默认（sessions.idle_exit_minutes，默认 10 分钟）。计时经
	// cfg.Clock 取（测试注入假时钟确定性推进）。负数同关闭。
	IdleExit time.Duration
	// Models 是可选模型与推理强度清单（票 58）：零值 = 内置默认（档位
	// haiku/sonnet/opus、四档推理强度、清单含“默认”项）。
	Models ModelsConfig
	// Security 是本机安全策略（票 23）：零值由 NewSessionManager 统一落
	// 默认（standard 档、默认 env 白名单、限额 60/h）。
	Security SecurityConfig
	// Audit 是本机审计（票 23）：nil = 不写文件（单测缺省），Record 是空操作。
	Audit *AuditLog
	// Identity / Devices / Pairing 是票 24 的本机身份与配对状态（都可为
	// nil——最小装配/旧测试）：Identity 是代理签名密钥（方向 2）与指纹来
	// 源；Devices 是已配对设备清单（每次校验重读盘，撤销即时生效）；
	// Pairing 是一次性配对会话（--pair 写、pair.request 消费）。
	Identity *Identity
	Devices  *DeviceStore
	Pairing  *PairSessionFile
	// OnPauseChange 是急停状态切换回调（票 27）：PauseCheck 观察到
	// false→true 或 true→false 时调用一次（锁外）。main 用它立即重发
	// whitelist.announce（paused 字段），网页据此显示/解除“已暂停”。
	OnPauseChange func(paused bool)
	// InboxAccept 是收件箱快路的自动接收开关（票 69）：main 按
	// versionAtLeast(versionLine, MinInboxClaudeVersion) 算；真时给自家进程
	// 的 --settings 并入 crossSessionInbound=accept（只影响那份临时文件）。
	InboxAccept bool
	// InboxDir 是会话收件箱索引目录（票 69）：空用缺省 ~/.hermes-agent/inbox；
	// 测试注入临时目录，绝不读写真实 HOME。
	InboxDir string
	// DialInbox 是收件箱连接的测试缝（票 69）：nil 用真管道/域套接字
	// （pipeOrUnixDialer）；单测用内存桩。
	DialInbox inboxDialer
}

// sessionState 是代理侧会话状态（agentserver 的封闭词汇）。
type sessionState = string

const (
	stateSpawning = agentserver.SessionStateSpawning
	stateRunning  = agentserver.SessionStateRunning
	stateIdle     = agentserver.SessionStateIdle
	stateExited   = agentserver.SessionStateExited
)

// flushThreshold 是待上传批量的条数上限：轮中消息太多时提前合帧上传，
// 不等 result（web 端增量拉取不必等整轮结束）。
const flushThreshold = 20

// DefaultDeltaFlush 是流式增量的合帧窗口（票 07）：同一 (stream_id,
// block_index) 的增量在窗口内拼成一段，合一个 messages.delta 帧——逐字
// 上传帧量太大，整轮等 result 又失去“逐字到达”。事件边界（assistant/
// user/result 等非增量事件）同样触发冲刷。
const DefaultDeltaFlush = 200 * time.Millisecond

// 历史回填的上限（票 49，spec 决策 55 A）：只传 transcript 的尾部——默认
// 最近 200 条、序列化后 256 KiB（与 messages.append 的分帧预算一致），按
// 先条数后字节的顺序裁剪，顺序不变、最新一条永不丢。
const (
	defaultBackfillLimit = 200
	maxBackfillBytes     = 256 << 10
)

// DefaultExitDrain 是进程退出后尾部事件排空的等待上限（票 49）：默认 2s，
// 防 claude 派生的后台进程占着 stdout 管道写端导致 EOF 迟迟不来。
// SessionConfig.ExitDrain 测试缝可收窄；负数 = 不等待（只取已缓冲事件）。
const DefaultExitDrain = 2 * time.Second

// DefaultRelaunchExitGrace 是切换模型时等旧进程退出的上限（票 58）：关
// stdin 后正常进程立刻收尾退出；到点仍未退出就 Kill（可能留半行，监视器
// 本就容忍半行），再继续重启。
const DefaultRelaunchExitGrace = 10 * time.Second

// TakeoverActiveWindow 是接管的 transcript 活跃窗口（票 22，spec 决策 34）：
// 目标 transcript 在该窗口内有写入即视为“本机可能仍在跑”——Hermes 只能
// 看见行状态，看不见本机交互窗口；mtime 是唯一可得的“本地是否活跃”硬
// 信号。窗口取 60 秒：正常轮间隙的静默几乎都超过它，而刚发生的写入逃不掉。
const TakeoverActiveWindow = 60 * time.Second

// takeoverActiveReason 是接管被拒时错误帧附带的面向用户原因（票 22）：
// 错误码 session_active_locally 是封闭词汇（api.md 代理通道），服务器侧
// 只记日志，带上具体文案让排障日志直接可读。
const takeoverActiveReason = "该会话最近仍有活动，可能正在电脑上运行；确认停止后重试"

// managedSession 是一个托管中的会话。
type managedSession struct {
	rowID     string
	claudeSID string
	state     sessionState
	proc      *claudeProcess
	// cwd 是会话的工作目录（spawn 帧带来，票 20 的 transcript 定位用）。
	cwd string
	// awaitingFirstInput 标记“spawn 后还没有任何消息写给 claude”（票 15
	// 实测）：CLI 在首条 stdin 行之前不输出（research 第 1 节），无首条消
	// 息的 resume/fork 的 spawning 窗口不会自然结束——第一条 message.send
	// 就是第一轮的输入，必须直写而不是排队（队列只在 result 边界放行，
	// 等不到 result）。带首条消息的 start/auto-resume 恒为 false。
	awaitingFirstInput bool
	// suppressReplay 是回填窗口（票 20）：回填上传后置位；与回填重复的
	// replay 用户回显丢弃、首个真实活动事件解除（见 replaySuppressed）。
	suppressReplay bool
	// suppressedUserTexts 是回填里的 user 文本集合（窗口内的重复判定键）。
	suppressedUserTexts map[string]bool
	// queue 是 spawning 窗口内排队的 message.send：首条 result 之后放行
	// （spec 3 决策 5：队列只在“等待首条 result”的窗口内使用）。
	queue []string
	// known 是 transcript 行身份集合（票 33）：自己子进程产出的行 uuid 由
	// handleEvent 注册（stdout 事件与 transcript 行同 uuid，2026-12-14 实
	// 测），监视器据此区分“自己写的行”与“外部追加”；监视器把判定过的行
	// 身份也登记进来（消费一次语义）。m.mu 内访问：会话循环与监视协程两边
	// 都要碰。
	known map[string]bool
	// sentPrompts 是本代理亲手交给 claude 的提示文本（票 38，spec 决策 46）：
	// CLI 写 transcript 用户行的时刻早于 stdout 回放（2026-12-15 实测滞后
	// 3.5~12.3s），监视器轮询落进滞后窗时“uuid 未注册”的判定会把网页自己
	// 发的提示误判成外部写入。条目是按内容认领的对照材料：写入成功时登记
	// （runSession 的首条提示与 handleMessageSend 的各直写分支），监视器按
	// 文本消费（消费一次），回放到达或 TTL 过期即剔除。m.mu 内访问：会话
	// 循环、指令通道与监视协程三方都要碰。
	sentPrompts []sentPrompt
	// stopRequested 标记“代理侧已请求停止当前轮”（票 39，spec 决策 47）：
	// 代理侧发起打断的四条路径（stop/interrupt/急停/deny_interrupt）仅在
	// running 轮上置位；CLI 的打断痕迹据此改写上传形态。m.mu 内访问。
	stopRequested bool
	// stopMarkerSeen 是“CLI 的打断痕迹确实到过”的证据标记（票 39 evidence
	// 规则）：收尾 result 只有带着证据才改写成白话“已停止”行——只请求未
	// 生效的 result 原样保留。m.mu 内访问。
	stopMarkerSeen bool
	// exiting 标记“本进程已到终局”：进程退出后的排空/收尾（票 42，此时到
	// 达的权限请求就地拒绝，不再转发成注定超时的审批卡），以及票 75 空闲
	// 退场看门狗关 stdin 后的窗口（stdin 已关、进程未及真正退出）——这个
	// 窗口里到达的 message.send 按“无存活进程”自动续开，不写必死的 stdin。
	// m.mu 内访问。
	exiting bool
	// exitReason 是本次进程退出的定性（票 75，取值 agentserver 的
	// SessionExitReason*）：空闲退场 = idle，随收尾的 exited 帧带出（服务
	// 器据此把行收敛为 idle 而不是 ended）；空串 = 既有语义（用户结束/崩溃
	// 等），帧不带 reason。看门狗在锁内置位，handleStop 清空（用户结束优
	// 先）。m.mu 内访问。
	exitReason string
	// idleGen 是空闲退场计时的代次（票 75）：result 边界每次启动计时 +1，
	// 用户点结束也 +1 作废挂起计时；看门狗到点核对代次，不一致即弃权。
	// m.mu 内访问。
	idleGen int
	// batch 是待上传的消息（按轮合帧）。
	batch []agentserver.IncomingMessage
	// perms 是等待服务器决策的权限转发（票 03）：按 tool_use_id 关联，
	// 决策帧经 HandleCommand 路由进来；进程退出后由 relay 清理。
	perms map[string]chan agentserver.Frame
	// deltas 是待合帧的流式增量（票 07）：键是 streamID+"\x00"+blockIndex，
	// 同键增量按到达序拼接；由 ~200ms 定时窗口或事件边界冲刷成
	// messages.delta 帧。生产路径只在会话循环协程读写（与 handleEvent/
	// flushDeltas 串行），仍统一在 m.mu 内访问——白盒测试直连 handleEvent。
	deltas map[string]*pendingDelta
	// 票 58：model/effort 是当前进程的 --model/--effort 原样值（default/空
	// 都表示不带参数）；pending* 是“下一轮生效”的取值（session.set_model
	// 记下，下一条 message.send 在 idle 时触发重启）；relaunch 非 nil 表示
	// 收尾时不要删会话，而是带新参数原地续开（见 session_model.go）。
	// 全部在 m.mu 内访问。
	model         string
	effort        string
	pendingModel  string
	pendingEffort string
	pendingSwitch bool
	relaunch      *relaunchPlan
}

// relaunchPlan 是一次“下一轮生效”的重启计划（票 58）：text 是触发重启的
// 那条消息，重启后由 runSession 作为首条输入写出。stale 是票 64 的标记：
// 上下文已旧（进程存活期间检出本机窗口写入）触发的重启——没有 pending 取
// 值时沿用当前 model/effort（否则会回落默认），审计落 follow.relaunch。
type relaunchPlan struct {
	text  string
	stale bool
}

// pendingDelta 是一个 (stream_id, block_index) 键的待发增量段。
type pendingDelta struct {
	streamID   string
	blockIndex int
	text       string
}

// deltaKey 构造增量累积键。
func deltaKey(streamID string, blockIndex int) string {
	return streamID + "\x00" + strconv.Itoa(blockIndex)
}

// SessionManager 管理全部托管会话。按会话行 ID 键控（行 ID 是服务器侧
// 稳定键；claude 会话键在分叉续开后会变）。
type SessionManager struct {
	mu       sync.Mutex
	sessions map[string]*managedSession
	cfg      SessionConfig
	// msgSeqCounter 是上传消息的批内序号（会话间共享递增即可：序号只是
	// 诊断与重发定位用，服务端 seq 由服务端分配）。
	msgSeqCounter int64
	// projectsRoot 是票 05b transcript 扫描的根（构造时解析一次）。
	projectsRoot string
	// msgTimes 是远程指令的滑动窗口（票 23）：session.start 与 message.send
	// 的到达时刻，超窗修剪；max_messages_per_hour 超限回 rate_limited。
	msgTimes []time.Time
	// paused 是急停哨兵的本地缓存（票 23）：PauseCheck/WatchPause 读到
	// 哨兵出现时置位并打断运行中的会话。
	paused bool
	// seenNonces 是指令 nonce 的滑动去重窗口（票 24）：键是
	// device_id + "\x00" + nonce，值是窗口到期时刻；nonceSeen 里修剪。
	seenNonces map[string]map[string]time.Time
	// remembered 是“本对话内不再询问”的已放行工具（票 28）：按会话行键控，
	// 进程退出（finishSession）即清空、代理重启即丢失——绝不落盘。
	remembered *rememberStore
	// watchCtx/watchCancel 是 transcript 监视协程与同步 worker 的生命周期
	// （票 33/64）：管理器关闭即取消，全部监视器与 worker 随之退出（进程退
	// 出后监视器不再有停止点——票 64 起跟随一直轮询，关闭只能取消）。票 64：
	// follow 是按会话行键控的跟随条目登记表（follow.go）；followSyncs 是尾
	// 部同步的待办队列（session.follow 帧入队，单 worker 串行消化，读循环
	// 不被文件读取阻塞）。
	watchCtx    context.Context
	watchCancel context.CancelFunc
	follow      map[string]*followEntry
	followSyncs chan *followEntry
	// images 是票 54 取图的进程内状态（进行中请求表、并发名额、滑动窗口）；
	// previews 是预览的有界内存缓存。都在 NewSessionManager 构造。
	images   *imageRegistry
	previews *previewCache
}

// NewSessionManager 构造会话管理器；MaxSessions 非正数回默认 3。
func NewSessionManager(cfg SessionConfig) *SessionManager {
	if cfg.MaxSessions <= 0 {
		cfg.MaxSessions = 3
	}
	if cfg.ProjectsRoot == "" {
		cfg.ProjectsRoot = defaultClaudeProjectsRoot()
	}
	if cfg.DeltaFlush == 0 {
		cfg.DeltaFlush = DefaultDeltaFlush
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	// 票 23：安全策略零值统一落默认（standard 档、默认 env 白名单、限额
	// 60/h）；strict 在 Resolved 内强制红=禁止。
	cfg.Security = cfg.Security.Resolved()
	// 票 33/64：监视协程与同步 worker 的生命周期挂在管理器上，Shutdown 一并
	// 取消（worker 在 main.go 接线启动；测试不自动启动，按需显式驱动）。
	watchCtx, watchCancel := context.WithCancel(context.Background())
	return &SessionManager{
		sessions:     map[string]*managedSession{},
		cfg:          cfg,
		projectsRoot: cfg.ProjectsRoot,
		remembered:   newRememberStore(),
		watchCtx:     watchCtx,
		watchCancel:  watchCancel,
		follow:       map[string]*followEntry{},
		followSyncs:  make(chan *followEntry, followSyncQueueSize),
		images:       newImageRegistry(cfg.ImageHourlyLimit),
		previews:     newPreviewCache(previewCacheMaxEntries, previewCacheMaxBytes, previewCacheTTL),
	}
}

// SendFrame 下发一帧（日志化包装 Upstream）。
func (m *SessionManager) SendFrame(frame agentserver.Frame) {
	if err := m.cfg.Upstream.Send(frame); err != nil {
		m.cfg.Log.Warn("failed to send frame", "type", frame.Type, "err", err)
	}
}

// Count 返回当前托管会话数。
func (m *SessionManager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// sessionError 回一帧错误（代理→服务器的 error 帧）。票 27 起同帧带回
// 被拒指令的会话行 ID（session_row_id）与帧型，服务器据此把拒绝路由成
// 用户可见的结果（会话收敛 ended / 回显标未送达）。
func (m *SessionManager) sessionError(frame agentserver.Frame, code string) {
	m.SendFrame(agentserver.Frame{
		Type:         agentserver.FrameError,
		Error:        code,
		Received:     frame.Type,
		SessionRowID: frame.SessionRowID,
	})
}

// HandleCommand 处理服务器下发的一条指令帧（client 的读循环串行调用）。
// 票 23：start/resume/send 三类远程指令先过本机策略入口门（mode=off 拒
// 一切、急停哨兵激活回 agent_paused、滑动窗口超限回 rate_limited）；
// stop/interrupt 是安全操作，永远放行（急停语义：随时能停）。
func (m *SessionManager) HandleCommand(frame agentserver.Frame) {
	switch frame.Type {
	case agentserver.FrameSessionStart, agentserver.FrameSessionResume, agentserver.FrameMessageSend,
		agentserver.FrameSessionSetModel, agentserver.FrameInstructionInterject:
		// 票 23 入口门：拒绝时只回错误帧，处理器与审计都不再走。票 58：
		// 切换模型与续开同一门槛（签名 + 急停 + 限流）。票 67：插话与发
		// 消息同一道门（ADR-0018）。
		if code := m.remoteGateCode(frame); code != "" {
			m.sessionError(frame, code)
			return
		}
	}
	switch frame.Type {
	case agentserver.FrameSessionStart:
		m.handleStart(frame)
	case agentserver.FrameSessionResume:
		m.handleResume(frame)
	case agentserver.FrameSessionStop:
		m.handleStop(frame)
	case agentserver.FrameSessionInterrupt:
		// 票 21（spec 决策 33）：打断当前生成，进程保留——与 stop 的本质
		// 区别就在这一分支不碰 stdin。
		m.handleInterrupt(frame)
	case agentserver.FrameMessageSend:
		m.handleMessageSend(frame)
	case agentserver.FrameSessionSetModel:
		// 票 58：切换下一轮的模型/推理强度（不打断正在跑的轮次）。
		m.handleSetModel(frame)
	case agentserver.FrameInstructionInterject:
		// 票 67：插话过门后回执（session_interject.go）——不起进程、不找会话。
		m.handleInterject(frame)
	case agentserver.FrameSessionFollow:
		// 票 64：跟随登记（C1）——只做校验与登记，尾部同步排进单 worker
		// 串行做，不阻塞读循环；不是用户指令，不过入口门、不签名。
		m.handleFollow(frame)
	case agentserver.FramePing:
		m.SendFrame(agentserver.Frame{Type: agentserver.FramePong})
	case agentserver.FramePermissionDecision:
		m.handlePermissionDecision(frame)
	case agentserver.FramePairRequest:
		// 票 24：配对请求（HTTP 端点转发而来）——验证与回执独立于会话通道。
		for _, out := range m.HandlePairRequest(frame) {
			m.SendFrame(out)
		}
	case agentserver.FrameResumableQuery:
		// 票 05b：扫描本地 transcripts 并回报；扫描在独立 goroutine 里跑。
		m.handleResumableQuery(frame)
	case agentserver.FrameDirList:
		// 票 12：列举白名单根下的直属子目录并回报；列举在独立 goroutine 里跑。
		m.handleDirList(frame)
	case agentserver.FrameFoldersQuery:
		// 票 43 增补：目录索引（侧边栏按目录分组的懒加载）；独立 goroutine。
		m.handleFoldersQuery(frame)
	case agentserver.FrameImageFetch:
		// 票 54：取图（策略门在处理器内逐道过）；执行体在独立 goroutine。
		m.handleImageFetch(frame)
	case agentserver.FrameImageAck:
		m.handleImageAck(frame)
	case agentserver.FrameImageCancel:
		m.handleImageCancel(frame)
	default:
		m.sessionError(frame, "unknown_frame")
	}
}

// handlePermissionDecision 路由服务器的决策帧（票 03）：按行定位本地会话、
// 按 tool_use_id 关联等待中的转发，投递给 relay 协程。行对不上回
// unknown_session（服务器侧只记日志）；tool_use_id 对不上直接丢弃——
// 那是决策晚到（进程已退出），请求行已是终态，没有可回执的对象。
func (m *SessionManager) handlePermissionDecision(frame agentserver.Frame) {
	m.mu.Lock()
	sess, ok := m.sessions[frame.SessionRowID]
	var wait chan agentserver.Frame
	if ok && sess.perms != nil {
		wait = sess.perms[frame.ToolUseID]
	}
	m.mu.Unlock()
	if !ok {
		m.sessionError(frame, "unknown_session")
		return
	}
	if wait == nil {
		m.cfg.Log.Warn("permission decision for unknown tool_use_id, dropped",
			"row_id", frame.SessionRowID, "tool_use_id", frame.ToolUseID)
		return
	}
	select {
	case wait <- frame:
	default:
		// relay 已收过一次回执（正常不会发生）：丢弃多余帧。
	}
}

// handleStart 处理 session.start：白名单校验（不在 → 回 error，不 spawn）、
// 并发上限、spawn、首条消息、spawning 状态上报。spawn 的公共路径在
// spawnAndRun（票 10 起与 resume/自动续开共用）。
func (m *SessionManager) handleStart(frame agentserver.Frame) {
	if frame.SessionRowID == "" || frame.ClaudeSessionID == "" {
		m.sessionError(frame, "invalid_frame")
		return
	}
	if err := m.spawnAndRun(frame, "start", frame.Text); err != nil {
		m.sessionError(frame, err.Error())
	}
}

// handleResume 处理 session.resume：原地续开（同 id）或分叉续开
// （--fork-session，新 id，ADR-0014）。续开必须在原目录（research 第 3 节：
// 跨目录 resume 失败），目录仍走白名单校验。
//
// 票 22（spec 决策 34）：fork=false 的原地续开就是接管路径（有行 hook 源、
// 无行+folder 单线，两路同帧）——spawn 前先过 transcript 活跃守卫：目标
// transcript 60 秒内有写入即拒绝（本机交互窗口可能还在跑，两个进程并发
// 写同一文件会损坏记录，且不可逆）。fork=true 写新文件，无并发风险，不
// 检查。拒绝发生在 spawn 之前：白名单/占位都还没碰，零清理成本。
func (m *SessionManager) handleResume(frame agentserver.Frame) {
	if frame.SessionRowID == "" || frame.ClaudeSessionID == "" {
		m.sessionError(frame, "invalid_frame")
		return
	}
	// 票 23：when_local_active 是票 22 守卫的开关——deny（默认）执行 mtime
	// 检查；allow 显式放行（用户明确接受并发写风险，本机配置权威）。
	guardEnabled := m.cfg.Security.WhenLocalActive != SecurityLocalAllow
	if !frame.Fork && guardEnabled && m.takeoverBlockedByActivity(frame.Cwd, frame.ClaudeSessionID) {
		m.cfg.Log.Warn("takeover rejected: transcript active recently",
			"row_id", frame.SessionRowID, "claude_session_id", frame.ClaudeSessionID)
		m.SendFrame(agentserver.Frame{
			Type:         agentserver.FrameError,
			Error:        "session_active_locally",
			Received:     frame.Type,
			SessionRowID: frame.SessionRowID,
			Message:      takeoverActiveReason,
		})
		return
	}
	kind := "resume"
	if frame.Fork {
		kind = "fork"
	}
	if err := m.spawnAndRun(frame, kind, frame.Text); err != nil {
		m.sessionError(frame, err.Error())
	}
}

// transcriptRecentlyActive 纯判定（票 22）：transcript 的修改时刻距 now
// 是否落在接管的活跃窗口内——严格小于（恰好 60 秒整已出窗，放行），阈值
// 两侧的行为由注入时钟的用例钉住。
func transcriptRecentlyActive(modTime, now time.Time) bool {
	return now.Sub(modTime) < TakeoverActiveWindow
}

// transcriptPath 是 cwd+会话键对应的本机 transcript 文件（~/.claude/
// projects/<编码目录>/<会话键>.jsonl）。回填（票 20）与接管守卫（票 22）
// 必须看同一个文件——定位收口在这里，两处不可能漂移。
func (m *SessionManager) transcriptPath(cwd, claudeSID string) string {
	return filepath.Join(m.projectsRoot, encodeProjectDir(cwd), claudeSID+".jsonl")
}

// takeoverBlockedByActivity 报告接管目标 transcript 是否在活跃窗口内有写
// 入（票 22）。文件缺失（本机从未跑过该会话/已被清理）与 cwd 缺失（无法
// 定位）都不拦——守卫只挡“确实活跃”的并发写，证据拿不到不能锁死正常
// 续开；权限等其他 stat 错误同样放行并记日志（与回填的“读不到只跳过”
// 同一取舍：增强不该拖垮主路径）。
func (m *SessionManager) takeoverBlockedByActivity(cwd, claudeSID string) bool {
	if cwd == "" {
		return false
	}
	path := m.transcriptPath(cwd, claudeSID)
	info, err := os.Stat(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			m.cfg.Log.Warn("takeover guard could not stat transcript, allowing resume",
				"path", path, "err", err)
		}
		return false
	}
	return transcriptRecentlyActive(info.ModTime(), m.cfg.Now())
}

// spawnAndRun 是 start/resume/自动续开共用的注册式 spawn：白名单校验（不
// 在 → 不 spawn，spec 3 决策 6：服务器永远无法命令代理访问白名单外目录）、
// 并发上限占位、spawn、登记、spawning 状态上报、起会话循环。返回的错误
// 串就是回给服务器的错误帧代码（folder_not_allowed/session_limit/
// spawn_failed），调用方原样回帧。
func (m *SessionManager) spawnAndRun(frame agentserver.Frame, kind, firstMessage string) error {
	if !m.cwdAllowed(frame.Cwd) {
		return errors.New("folder_not_allowed")
	}
	// 票 58：取值在占名额之前解析——清单外的模型/推理强度直接回
	// model_not_allowed，不 spawn、不占并发名额（与白名单同一顺序）。
	model, effort, err := m.resolveModelChoice(frame.Model, frame.Effort)
	if err != nil {
		return err
	}
	if !m.reserveSlot(frame) {
		return errors.New("session_limit")
	}
	// 票 23 最小权限：工具面收窄（MCP 隔离 / settings ask/deny / observe
	// 只读工具 / deny 裸名移除）+ 环境净化（env_allow 白名单）。临时 JSON
	// 文件随进程退出删除。票 69：InboxAccept 为真时这份只对该进程生效的
	// --settings 并入 crossSessionInbound=accept（收件箱快路的自动接收）。
	sec, err := buildSecuritySpawn(m.cfg.Security, m.cfg.InboxAccept)
	if err != nil {
		m.releaseSlot(frame.SessionRowID)
		m.cfg.Log.Warn("failed to build security spawn args", "row_id", frame.SessionRowID, "err", err)
		return errors.New("spawn_failed")
	}
	args := claudeArgs(kind, frame.ClaudeSessionID)
	// 票 58：--model / --effort 追加在会话键参数之后、安全参数之前（取值
	// 为空或 default 时 modelArgs 返回空——与老行为逐字节一致）。
	args = append(args, modelArgs(model, effort)...)
	if sec != nil {
		args = append(args, sec.args...)
	}
	env := buildClaudeEnv(os.Environ(), m.cfg.Security.EnvAllow)
	spawnOpts := []ClaudeSpawnOption{WithEnv(env)}
	if sec != nil && sec.tempDir != "" {
		spawnOpts = append(spawnOpts, WithCleanup(sec.cleanup))
	}
	proc, err := spawnClaude(context.Background(), m.cfg.ClaudePath, frame.Cwd,
		args, spawnOpts...)
	if err != nil {
		if sec != nil {
			sec.cleanup()
		}
		m.releaseSlot(frame.SessionRowID)
		m.cfg.Log.Warn("failed to spawn claude", "row_id", frame.SessionRowID, "kind", kind, "err", err)
		return errors.New("spawn_failed")
	}
	sess := &managedSession{
		rowID:     frame.SessionRowID,
		claudeSID: frame.ClaudeSessionID,
		state:     stateSpawning,
		proc:      proc,
		cwd:       frame.Cwd,
		// 票 58：当前进程实际使用的取值（重启路径据此判断/展示）。
		model:  model,
		effort: effort,
		// 无首条消息的 resume/fork：claude 在等第一行 stdin（票 15）。
		awaitingFirstInput: firstMessage == "",
	}
	// 票 64：跟随条目随 spawn 登记（新建、续开、分叉、换模型重启都走这条
	// 路径）；会话的 known 集合就是条目的集合（监视器读条目）。
	entry, _ := m.registerFollow(frame.SessionRowID, frame.ClaudeSessionID, frame.Cwd)
	sess.known = entry.known
	m.mu.Lock()
	// 票 64：条目跟上本次 spawn；上下文已旧的标记随新进程清除；条目记住
	// 本代理的进程（rebind 与守卫取料）。
	entry.claudeSID = frame.ClaudeSessionID
	entry.cwd = frame.Cwd
	entry.staleContext = false
	entry.lastProc = proc
	// 票 58：占位会话上的 pending 切换带到真会话（窗口内的 set_model 不丢）。
	if old := m.sessions[frame.SessionRowID]; old != nil && old.pendingSwitch {
		sess.pendingSwitch = true
		sess.pendingModel = old.pendingModel
		sess.pendingEffort = old.pendingEffort
	}
	m.sessions[frame.SessionRowID] = sess
	m.mu.Unlock()
	m.reportState(sess, stateSpawning)
	// 票 75 审查：无首条消息的 resume/fork 停在 spawning 等第一条输入——
	// “复制一份继续/在电脑上继续”拉起后没人发话的进程最能空闲，同样起空
	// 闲计时（到点无人发话就退场，行保持空闲；首条输入一到计时自然让位）。
	if sess.awaitingFirstInput {
		m.mu.Lock()
		m.scheduleIdleExitLocked(sess)
		m.mu.Unlock()
	}
	// 票 64：同步 + 起监视器 + 会话循环在同一协程里串行（同步先于一切事件
	// 上传；监视器从同步偏移起，没有盲窗）。
	go m.startFollow(sess, firstMessage, frame.ImportHistory)
	return nil
}

// tryAutoResume 对“行无存活进程”的 message.send 做原地续开后投递（票 10
// 场景 C）：帧带 cwd 与会话键才尝试（服务器侧会话行的权威数据）；白名单
// 与并发上限照旧。接管成功或已回具体错误帧时返回 true（调用方不再回
// unknown_session）；帧缺 cwd（旧服务器）返回 false——语义保持不变。
func (m *SessionManager) tryAutoResume(frame agentserver.Frame) bool {
	if frame.Cwd == "" || frame.ClaudeSessionID == "" || frame.SessionRowID == "" {
		return false
	}
	if err := m.spawnAndRun(frame, "resume", frame.Text); err != nil {
		// 续开被拒（白名单外/超限/spawn 失败）：回具体错误帧——服务器侧
		// 只记日志，具体代码比 unknown_session 更可排障。
		m.sessionError(frame, err.Error())
		return true
	}
	return true
}

// resumeForSend 是“行上没有存活进程”的发话路径（票 10 场景 C；票 75 审查
// 起空闲退场的窗口同样走这里）：等本行上一个进程真正退出并记下退出时刻
// （票 64 的归因材料），过活跃守卫，再按帧上的 cwd 原地 --resume 自动续开
// 后投递；帧缺 cwd（旧服务器帧）回 unknown_session。
func (m *SessionManager) resumeForSend(frame agentserver.Frame) {
	// 票 64：先等本行上一个进程真正退出并记下退出时刻（单写者；守卫的
	// 归因材料——只靠监视器下一拍来记，结束后立刻再发会被误拒）。
	m.awaitRowExit(frame.SessionRowID)
	// 票 64 守卫 (A)：自动续开前判“本机窗口可能正在写”，命中回
	// session_active_locally（再起一个进程会坏记录）。
	if m.autoResumeBlocked(frame) {
		m.SendFrame(agentserver.Frame{
			Type:         agentserver.FrameError,
			Error:        agentserver.AgentRejectSessionActiveLocally,
			Received:     frame.Type,
			SessionRowID: frame.SessionRowID,
			Message:      takeoverActiveReason,
		})
		return
	}
	if m.tryAutoResume(frame) {
		return
	}
	m.sessionError(frame, "unknown_session")
}

// handleMessageSend 处理 message.send：spawning 排队、running/idle 直写
// （idle 的直写就是下一轮的开始）、无存活进程时先试自动续开（票 10 场景
// C）：帧带 cwd（服务器侧会话行的权威数据）就按原会话 --resume 重启进程
// 再投递——等效于 claude code 里直接继续打字，ADR-0014 原地续开
// （fork=false），消息不再凭空消失。cwd 缺失（旧服务器帧）回 unknown_session。
func (m *SessionManager) handleMessageSend(frame agentserver.Frame) {
	m.mu.Lock()
	sess, ok := m.sessions[frame.SessionRowID]
	if !ok {
		m.mu.Unlock()
		m.resumeForSend(frame)
		return
	}
	// 票 75 审查：空闲退场的窗口里（看门狗已关 stdin、进程还没真正退出、
	// 收尾还没跑）到达的消息不写必死的 stdin——按“无存活进程”收：摘出会
	// 话表，等退出、过守卫、自动续开。idle 轮间与“等首条输入”的 spawning
	// 都适用（两者正是计时会启动的状态）。
	if sess.exiting && (sess.state == stateIdle || sess.awaitingFirstInput) {
		if m.sessions[frame.SessionRowID] == sess {
			delete(m.sessions, frame.SessionRowID)
		}
		m.mu.Unlock()
		m.resumeForSend(frame)
		return
	}
	switch sess.state {
	case stateSpawning:
		// 无首条消息的 resume/fork（票 15 实测回归）：CLI 在首条 stdin 行之
		// 前不输出（research 第 1 节），spawning 窗口不会自然结束——这条消
		// 息就是第一轮的输入，直写（写成功即转 running，后续消息按 steering
		// 语义处理）；排队会让它死等首个 result。带首条消息的 start/auto-
		// resume 不受影响（awaitingFirstInput=false，照旧排队保序）。
		if sess.awaitingFirstInput {
			err := sess.proc.SendUserMessage(frame.Text)
			if err == nil {
				sess.state = stateRunning
				sess.awaitingFirstInput = false
				// 票 38：写入成功才登记（失败时没有行会落盘，登记只会误吞
				// 同文本的外部行）。
				m.promptWrittenLocked(sess, frame.Text)
			}
			m.mu.Unlock()
			if err != nil {
				m.cfg.Log.Warn("failed to send first input to claude", "row_id", sess.rowID, "err", err)
				m.sessionError(frame, "send_failed")
			}
			return
		}
		// 首条 result 之前：排队（轮边界串行化，spec 3 决策 5）。
		sess.queue = append(sess.queue, frame.Text)
		m.mu.Unlock()
		return
	case stateRunning, stateIdle:
		// 票 64 守卫 (B)：idle 且 60 秒内有本机窗口行或有挂起观察行——上下
		// 文刚被电脑分叉，不能照旧写给旧进程，命中回同一错误帧。
		if sess.state == stateIdle && m.staleRelaunchBlockedLocked(sess.rowID) {
			m.mu.Unlock()
			m.SendFrame(agentserver.Frame{
				Type:         agentserver.FrameError,
				Error:        agentserver.AgentRejectSessionActiveLocally,
				Received:     frame.Type,
				SessionRowID: frame.SessionRowID,
				Message:      takeoverActiveReason,
			})
			return
		}
		// 票 58/64：空闲且有待切换的取值（票 58）或上下文已旧（票 64）——
		// 不直写旧进程，等它退出后原地续开（pending 取值优先；纯 stale 用
		// 当前取值）；进行中的轮次不碰（标记留到下一次 idle 发送）。
		entry := m.follow[sess.rowID]
		stale := entry != nil && entry.staleContext
		if sess.state == stateIdle && (sess.pendingSwitch || stale) {
			old := m.triggerRelaunchLocked(sess, frame, stale)
			m.mu.Unlock()
			if old != nil {
				_ = old.CloseStdin()
			}
			return
		}
		err := sess.proc.SendUserMessage(frame.Text)
		if err == nil {
			sess.state = stateRunning
			// 票 38：idle 直写（下一轮的开始）与运行中 steering 都在此处；
			// spawning 队列在 result 边界放行时重新走回本分支，登记随之
			// 发生（队列条目不在入队时登记——写入成功才算数）。
			m.promptWrittenLocked(sess, frame.Text)
		}
		m.mu.Unlock()
		if err != nil {
			m.cfg.Log.Warn("failed to send message to claude", "row_id", sess.rowID, "err", err)
			m.sessionError(frame, "send_failed")
		}
		return
	default:
		m.mu.Unlock()
		m.sessionError(frame, "unknown_session")
	}
}

// handleStop 处理 session.stop：interrupt（research 第 7 节）并关 stdin；
// 进程退出后由会话循环上报 exited。票 23：本机审计记录远程发起的停止。
// 票 39：stop 也是“代理侧发起的打断”——仅 running 轮置位请求标记，打断
// 痕迹与收尾 result 走“已停止”证据链（见 stopmarker.go）。
// 票 60：行上没有存活进程（远程助手重启后留下的空闲行）不再回
// unknown_session——按“已经结束”收：上报 session.state exited（行 ID 与
// 会话键用帧里的值），服务器据此把行收敛成“已结束”；审计照常落，与有
// 进程的 stop 同口径。
func (m *SessionManager) handleStop(frame agentserver.Frame) {
	m.mu.Lock()
	sess, ok := m.sessions[frame.SessionRowID]
	live := ok && sess.state != stateExited
	if ok {
		// 票 58：用户要停，不再重启——收尾时走原退出路径。
		sess.relaunch = nil
		// 票 75：用户点结束优先于空闲计时——作废挂起的空闲计时、清掉已定
		// 性的退场原因，此后收尾按老语义上报（行收敛已结束）。
		sess.idleGen++
		sess.exitReason = ""
		m.requestStopLocked(sess) // 票 39：running/spawning 轮置位（见 stopmarker.go）
	}
	m.mu.Unlock()
	m.cfg.Audit.Record(AuditEntry{
		Action:       "session.stop",
		SessionRowID: frame.SessionRowID,
		ClientIP:     frame.ClientIP,
	})
	if !live {
		m.reportStateByID(frame.SessionRowID, frame.ClaudeSessionID, stateExited)
		return
	}
	_ = sess.proc.Interrupt()
	_ = sess.proc.CloseStdin()
}

// handleInterrupt 处理 session.interrupt（票 21，spec 决策 33）：只打断当
// 前轮（Interrupt），**不 CloseStdin**——进程保留，claude 中断当前动作并
// 吐 result（research 第 7 节），会话循环照常走轮边界：白话“已停止”轮次
// 结束行落库（票 39）、状态收敛 idle、会话可继续。这是与 handleStop 的
// 本质区别：
// stop = Interrupt+CloseStdin（打断后进程在当前轮结束即退出，web 可
// resume）；interrupt = claude code 的 Esc 等价（下一轮零启动成本）。
// 幂等：claude 对空闲进程 Interrupt 无害（已 idle 再点安全）；行无存活
// 进程回 unknown_session（服务器只记日志）——票 60 起 stop 的无存活进程
// 分支改为按“已结束”上报 exited，两者不再同口径：interrupt 后会话仍可
// 继续，不该收敛成已结束。
// 票 39：interrupt 也是“代理侧发起的打断”——仅 running 轮置位请求标记
// （打断痕迹与收尾 result 走“已停止”证据链，见 stopmarker.go）；标记的
// 清除只由收尾 result 或 finishSession 完成。
func (m *SessionManager) handleInterrupt(frame agentserver.Frame) {
	m.mu.Lock()
	sess, ok := m.sessions[rowIDOf(frame)]
	live := ok && sess.state != stateExited
	if ok {
		m.requestStopLocked(sess) // 票 39：running/spawning 轮置位（见 stopmarker.go）
	}
	m.mu.Unlock()
	if !live {
		m.sessionError(frame, "unknown_session")
		return
	}
	m.cfg.Audit.Record(AuditEntry{
		Action:       "session.interrupt",
		SessionRowID: rowIDOf(frame),
		ClientIP:     frame.ClientIP,
	})
	if err := sess.proc.Interrupt(); err != nil {
		m.cfg.Log.Warn("failed to interrupt claude", "row_id", sess.rowID, "err", err)
	}
}

// rowIDOf 取指令帧的会话行 ID（审计取值的收口点，票 23）。
func rowIDOf(frame agentserver.Frame) string {
	return frame.SessionRowID
}

// cwdAllowed 报告目录是否可用来 spawn（票 12，spec 增补 III 决策 17：
// 白名单条目是“目录及其全部子树”）：cwd 在任一白名单根的子树内即放行。
// 判定与服务端共用同一纯函数（agentserver.UnderWhitelist）——两侧对账
// 才是同一把尺子（spec 3 决策 6）。
func (m *SessionManager) cwdAllowed(cwd string) bool {
	return agentserver.UnderWhitelist(cwd, m.cfg.Folders)
}

// reserveSlot 占一个并发名额：会话已存在（重复指令）或超过上限时失败。
func (m *SessionManager) reserveSlot(frame agentserver.Frame) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.sessions[frame.SessionRowID]; dup {
		return false
	}
	if len(m.sessions) >= m.cfg.MaxSessions {
		return false
	}
	// 占位先登记，spawn 失败再释放：并发指令不会双双越限。
	m.sessions[frame.SessionRowID] = &managedSession{rowID: frame.SessionRowID, state: stateSpawning}
	return true
}

// releaseSlot 释放占位（spawn 失败时）。
func (m *SessionManager) releaseSlot(rowID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, rowID)
}

// startFollow 是 spawn 路径的跟随接线（票 64）：条目已有监视器（同行重开
// ——监视器归条目所有，没有盲窗）直接跑会话循环；否则先做尾部同步（行上
// 没有消息=回填语义不带 origin，否则带 origin=local_window 的补齐），再从
// 同步偏移起监视器，最后跑会话循环（同步先于一切事件上传）。同步本身见
// follow.go 的 syncBeforeWatch。
func (m *SessionManager) startFollow(sess *managedSession, firstMessage string, importHistory bool) {
	m.mu.Lock()
	entry := m.follow[sess.rowID]
	hasWatcher := entry != nil && entry.w != nil
	m.mu.Unlock()
	if entry != nil && !hasWatcher {
		m.syncBeforeWatch(sess, entry, importHistory)
	}
	m.runSession(sess, firstMessage)
}

// runSession 是一个会话的生命周期循环：消费子进程事件、按轮合帧上传、
// 推进状态机，直到进程退出。
func (m *SessionManager) runSession(sess *managedSession, firstMessage string) {
	if firstMessage != "" {
		if err := sess.proc.SendUserMessage(firstMessage); err != nil {
			m.cfg.Log.Warn("failed to send first message", "row_id", sess.rowID, "err", err)
		} else {
			// 票 38：spawn 首条提示（start/resume/自动续开共用）在写入成功
			// 时登记——监视器按内容认领自己的滞后行靠这份对照材料。
			m.registerSentPrompt(sess, firstMessage)
		}
	}
	flushTick := time.NewTicker(m.cfg.DeltaFlush)
	defer flushTick.Stop()
	for {
		select {
		case ev, ok := <-sess.proc.Events():
			if !ok {
				m.finishSession(sess)
				return
			}
			m.handleEvent(sess, ev)
		case <-sess.proc.Wait():
			// 票 49：进程退出时事件通道里常还缓冲着尾部事件（打断标记、
			// result、最后一段助手文本）——select 两分支同就绪时随机选择，
			// 直接收尾会把它们丢掉（网页少最后几条消息；行 uuid 不注册 →
			// 票 40 的观察期把这些行判成外部行）。先排空再收尾。
			m.drainTailEvents(sess)
			m.finishSession(sess)
			return
		case <-flushTick.C:
			// 合帧窗口到点：把累积的增量合成 messages.delta 发出（票 07）。
			m.flushDeltas(sess)
		}
	}
}

// drainTailEvents 在进程退出后排空事件通道里的尾部事件（票 41，spec 决策
// 49）：持续取事件并照常 handleEvent，直到通道关闭（读协程读到 EOF 后关闭
// 通道）或超过有界等待——上限防 claude 派生的后台进程占着 stdout 管道写端
// 导致 EOF 迟迟不来（默认 2s，SessionConfig.ExitDrain 测试缝；负数 = 不等
// 待）。到上限后再做一次非阻塞清尾：已缓冲的事件是可投递的，不取白丢；此
// 后才由调用方 finishSession 收尾。排空期间消费者仍在取事件，读协程不会因
// 缓冲满而丢行。
func (m *SessionManager) drainTailEvents(sess *managedSession) {
	// 票 42：标记“进程已退出”——排空期间到达的权限请求就地拒绝（见
	// handleEvent 的分支）。
	m.mu.Lock()
	sess.exiting = true
	m.mu.Unlock()
	bound := m.cfg.ExitDrain
	if bound == 0 {
		bound = DefaultExitDrain
	}
	if bound < 0 {
		bound = 0
	}
	// 票 42 Fix 3：截止是硬上限——每处理完一个事件就检查一次（旧实现里
	// deadline 分支持续就绪，概率性多处理约一个事件）。
	boundAt := m.cfg.Now().Add(bound)
	deadline := time.After(bound)
	for {
		select {
		case ev, ok := <-sess.proc.Events():
			if !ok {
				return // 通道已关闭（EOF）：排空完成
			}
			m.handleEvent(sess, ev)
			if !m.cfg.Now().Before(boundAt) {
				return // 已过界：不再多处理事件
			}
		case <-deadline:
			// 上限到：不再等 EOF，但已缓冲的事件继续非阻塞取完再收尾。
			for {
				select {
				case ev, ok := <-sess.proc.Events():
					if !ok {
						return
					}
					m.handleEvent(sess, ev)
				default:
					return
				}
			}
		}
	}
}

// denyExitedPermission 就地拒绝一条进程退出后才到达的权限请求（票 42）：
// 复用本机 deny 的写回执路径（RespondPermission deny + 审计），并留一行系统
// 说明——网页看到已决痕迹，而不是一张永远等不到决策的审批卡。
func (m *SessionManager) denyExitedPermission(sess *managedSession, ask permissionAsk) {
	if err := sess.proc.RespondPermission(ask.RequestID, permissionReply{
		Allow:   false,
		Message: "进程已退出",
	}); err != nil {
		m.cfg.Log.Warn("failed to write deny for permission after process exit",
			"row_id", sess.rowID, "err", err)
	}
	m.cfg.Audit.Record(AuditEntry{
		Action:       "permission.denied",
		SessionRowID: sess.rowID,
		Tool:         ask.ToolName,
		Decision:     agentserver.PermissionDecisionDeny,
		Reason:       "process_exited",
	})
	m.appendSystemNote(sess, fmt.Sprintf("进程已退出，已自动拒绝：%s", ask.ToolName))
}

// flushDeltas 取走会话累积的全部增量并逐键发出 messages.delta（只在会话
// 循环协程上调用：与 handleEvent 串行，帧序与事件序一致）。
func (m *SessionManager) flushDeltas(sess *managedSession) {
	m.mu.Lock()
	pending := sess.deltas
	sess.deltas = nil
	m.mu.Unlock()
	m.sendDeltas(sess.rowID, pending)
}

// sendDeltas 按键把累积段发出（帧序按 map 遍历无序——不同键之间本无顺序
// 契约，前端按键累积渲染）。
func (m *SessionManager) sendDeltas(rowID string, pending map[string]*pendingDelta) {
	for _, pd := range pending {
		m.SendFrame(agentserver.Frame{
			Type:            agentserver.FrameMessagesDelta,
			ClaudeSessionID: rowID,
			StreamID:        pd.streamID,
			BlockIndex:      pd.blockIndex,
			Text:            pd.text,
		})
	}
}

// handleEvent 处理一条子进程事件：归一化上传、会话键追踪、状态推进。
func (m *SessionManager) handleEvent(sess *managedSession, ev claudeEvent) {
	// 票 33：自己子进程产出的行 uuid 先行注册（transcript 行与 stdout 事件
	// 同 uuid，2026-12-14 实测）——放在回填抑制检查之前：被丢弃的重复
	// replay 也对应着子进程写出的行，身份不能漏。空 uuid 跳过（老版本
	// CLI 没有公共字段时监视退化为哈希判定，见 watch.go）。
	// 票 38：与 uuid 注册同一把锁，user 文本事件顺带移除对应的“已发提示”
	// 条目（回放已到，条目不必久留——留着只会让 TTL 内同文本的外部行被误
	// 吞；监视器已按文本消费过的条目此处是空操作）。
	if ev.UUID != "" || ev.Type == "user" {
		m.mu.Lock()
		if sess.known == nil {
			sess.known = map[string]bool{}
		}
		if ev.UUID != "" {
			sess.known[ev.UUID] = true
		}
		if ev.Type == "user" {
			m.consumeSentPromptEventLocked(sess, ev)
		}
		m.mu.Unlock()
	}
	// 票 20：回填窗口内的重复 replay 丢弃（见 replaySuppressed）。
	if m.replaySuppressed(sess, ev) {
		return
	}
	if ev.Type == eventPermissionRequest && ev.Permission != nil {
		// 票 42：进程已退出（收尾/排空阶段）时的权限请求不再转发——网页
		// 会得到一张注定超时的审批卡；就地 deny 并留一行说明。
		m.mu.Lock()
		exiting := sess.exiting
		m.mu.Unlock()
		if exiting {
			m.denyExitedPermission(sess, *ev.Permission)
			return
		}
		// 权限请求（票 03）：转发服务器并在自己的协程里等决策——不堵住
		// 会话循环（session.stop 等指令照常处理；claude 在等回执期间本就
		// 不会再产生事件）。
		go m.relayPermission(sess, *ev.Permission)
		return
	}
	// 票 39：user 事件的打断痕迹在归一化之前按原始块文本处理——工具打断
	// 变体藏在 tool_result 的原始输出里，toolResultSummary 的 ~80 rune 截断
	// 会把长输出后面的变体截丢，必须先改写再摘要；纯打断标记的 text 块也
	// 在此移除（可见痕迹由随后的“已停止”轮次结束行表达）。命中即落证据
	// （stopMarkerSeen）；标记不在场时块原样返回。
	if ev.Type == "user" {
		m.mu.Lock()
		ev.Blocks = m.applyStopEvidenceToBlocksLocked(sess, ev.Blocks)
		m.mu.Unlock()
	}
	msgs, sid := normalizeEvent(ev)
	isInit := ev.Type == "system" && ev.Subtype == "init"
	// 流式增量（票 07）：不进消息流，按 (stream_id, block_index) 累积待合帧。
	if ev.Type == eventStreamDelta {
		m.mu.Lock()
		key := deltaKey(ev.StreamID, ev.BlockIndex)
		pd := sess.deltas[key]
		if pd == nil {
			pd = &pendingDelta{streamID: ev.StreamID, blockIndex: ev.BlockIndex}
			if sess.deltas == nil {
				sess.deltas = map[string]*pendingDelta{}
			}
			sess.deltas[key] = pd
		}
		pd.text += ev.DeltaText
		m.mu.Unlock()
		return
	}
	// 事件边界：非增量事件到来时先冲掉累积增量，保证浏览器侧流式片段先于
	// 权威内容（终稿随本事件上传）到达。result 是轮边界：按票 07 契约清空
	// 累积状态——残留增量属于上一轮，补发只会渲染出过期碎片（终稿已落库）。
	m.mu.Lock()
	var boundaryDeltas map[string]*pendingDelta
	if ev.Type == "result" {
		sess.deltas = nil // 轮边界清空累积状态（票 07）
		// 票 39（evidence 规则）：只有 CLI 的打断痕迹确实到过（证据在场）
		// 才把轮次结束行改写成白话“已停止”形态（与成功态同一模板，不带
		// errors 附言）——用户自己点的停止不是错误，CLI 的原始诊断不进对
		// 话时间线；只请求未生效的 result 原样保留：success 照常，真实错误
		// 保留完整原文（票 34 的规则不变）。读位即清位：两个标记只覆盖紧
		// 接着的这个 result。
		if m.takeStopEvidenceLocked(sess) {
			msgs = stoppedResultMessages(ev)
		}
	} else if len(sess.deltas) > 0 {
		boundaryDeltas = sess.deltas
		sess.deltas = nil
	}
	// 会话键追踪：分叉续开的新 ID 从 init 发现（research 第 2 节：会话键
	// 一律用 session_id，重复出现的 init 不是新会话）。init 同时是
	// spawning → running 的推进点（本地状态与上报一致）。票 64：跟随条目
	// 随分叉换键——监视器每拍重读条目的会话键，随之切到新 transcript。
	if isInit {
		if sid != "" && sid != sess.claudeSID {
			sess.claudeSID = sid
			if entry := m.follow[sess.rowID]; entry != nil {
				entry.claudeSID = sid
			}
		}
		sess.state = stateRunning
	}
	sess.batch = append(sess.batch, m.toIncomingLocked(msgs)...)
	shouldFlush := len(sess.batch) >= flushThreshold
	switch ev.Type {
	case "result":
		// result 是轮边界：会话置 idle，批量放行，队列里的消息开下一轮。
		sess.state = stateIdle
		shouldFlush = true
	case "user":
		// stdin 回显一到就上传：web 端自己发的消息不必等整轮结束才看见。
		if ev.IsReplay {
			shouldFlush = true
		}
	}
	// 只在真正放行时取走批量：不到边界的事件留在 batch 里等轮边界。
	var batch []agentserver.IncomingMessage
	if shouldFlush {
		batch = sess.batch
		sess.batch = nil
	}
	// 队列只在轮边界（result）放行：中间事件不能把排队的消息偷走。
	var queued []string
	if ev.Type == "result" {
		queued = sess.queue
		sess.queue = nil
		// 票 75：干净的轮边界才启动空闲退场计时——刚放行了队列消息的边界
		// 不算，那些消息马上开新一轮，由它们自己的 result 重新计时。
		if len(queued) == 0 {
			m.scheduleIdleExitLocked(sess)
		}
	}
	rowID := sess.rowID
	claudeSID := sess.claudeSID
	m.mu.Unlock()

	m.sendDeltas(rowID, boundaryDeltas)
	if len(batch) > 0 {
		m.sendAppend(rowID, batch)
	}
	if isInit {
		// spawning → running 的推进点：首条 init（首条消息发出后才出现）。
		m.reportStateByID(rowID, claudeSID, stateRunning)
	}
	if ev.Type == "result" {
		m.reportStateByID(rowID, claudeSID, stateIdle)
		// 队列放行：直写 stdin 开新一轮。
		for _, text := range queued {
			m.handleMessageSend(agentserver.Frame{
				Type:         agentserver.FrameMessageSend,
				SessionRowID: rowID,
				Text:         text,
			})
		}
	}
}

// backfillHistory 读取本机 transcript 并回填历史（票 20，spec 决策 32；票
// 64 起瘦身为尾部同步 + 回放抑制集合）：resume 带 import_history 时（服务
// 器判定目标行还没有任何 agent 消息）把 transcript 尾部按原顺序、原
// timestamp 折算上传；来源不带 origin（行上没有消息，这是第一次同步）。
//
// WHY 在会话循环起跑时读“spawn 帧里的会话键”对应的 transcript，而不是等
// init 后读当前键：原地接管的会话键不变，两者同文件；分叉（fork）的源
// transcript 与分叉出的内容相同（claude 复制历史），而新键与新文件要到
// init 才出现——spawn 时就读，不发消息也有历史可看（票 15 实测）。幂等由
// 服务器保证（行有消息后不再置 import_history）；同步带 uuid 后服务端按
// 它去重再兜一层。读不到只记日志跳过、返回 -1（调用方不起监视器：从 0
// 起会把整份记录当成新增）。返回读到的字节偏移（监视器起点）。
func (m *SessionManager) backfillHistory(sess *managedSession) int64 {
	batch, offset, _, err := m.syncTail(sess.rowID, sess.claudeSID, sess.cwd, false)
	if err != nil {
		return -1
	}
	if len(batch) == 0 {
		return offset
	}
	// 记录回填里的 user 文本集合，作为回填窗口内 replay 重复的判定键
	// （见 replaySuppressed）；只登记实际上传的那一截。
	m.mu.Lock()
	texts := make(map[string]bool, len(batch))
	for i := range batch {
		if batch[i].Role == "user" && batch[i].ContentType == "text" {
			// 票 54：占位与工具摘要不进 replay 判定键——回放抑制只对照
			// 真实用户文本。
			texts[batch[i].Text] = true
		}
	}
	sess.suppressedUserTexts = texts
	sess.suppressReplay = true
	m.mu.Unlock()
	m.sendAppend(sess.rowID, batch)
	return offset
}

// replaySuppressed 报告回填窗口内是否丢弃这条事件（票 20）：与回填内容
// 重复的 replay 用户回显丢弃——claude --replay-user-messages 的回显带
// isReplay:true，若 CLI 在续开时回放历史用户消息（不同版本行为可能不同），
// 回填已覆盖同样的内容，重复上传会在网页出现两份。2.1.91 实测（本地
// --resume 抓 stdout）：resume 只回显 stdin 新消息、不回放历史——所以
// 这条防重复是防御性兼容，正常路径它什么都不丢。与回填不重复的 replay
// 是新一轮的真实回显（web 发出的消息），放行并解除窗口；assistant/result
// 等真实活动事件同样解除；system（init 等）与流式增量是过程事件，不解除
// 窗口（init 先于一切真实内容，解除太早会让窗口失效）。
func (m *SessionManager) replaySuppressed(sess *managedSession, ev claudeEvent) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !sess.suppressReplay {
		return false
	}
	if ev.Type == "user" && ev.IsReplay {
		msgs := userMessages(ev)
		dup := len(msgs) > 0
		for _, msg := range msgs {
			if !sess.suppressedUserTexts[msg.Text] {
				dup = false
			}
		}
		if dup {
			return true // 与回填重复：丢弃（回填已覆盖同样内容）
		}
		sess.suppressReplay = false // 真实新消息的回显：放行并解除窗口
		return false
	}
	switch ev.Type {
	case "system", eventStreamDelta:
		return false // 过程事件不解除窗口
	}
	sess.suppressReplay = false // 首个真实活动事件：解除窗口
	return false
}

// relayPermission 转发一次 can_use_tool（票 03）：上传 permission.request，
// 等服务器的决策帧（或进程退出）再写回执。等待在自己的协程里，决策期间
// 会话循环与指令通道不受阻塞；其他会话天然独立（每会话一个进程）。
// 服务器按协议总会给回执（超时路径兜底 deny），代理只转发不超时。
func (m *SessionManager) relayPermission(sess *managedSession, ask permissionAsk) {
	m.mu.Lock()
	if sess.perms == nil {
		sess.perms = map[string]chan agentserver.Frame{}
	}
	wait := make(chan agentserver.Frame, 1)
	sess.perms[ask.ToolUseID] = wait
	rowID, claudeSID := sess.rowID, sess.claudeSID
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(sess.perms, ask.ToolUseID)
		m.mu.Unlock()
	}()
	// 票 23 本机策略门：deny 规则 / observe 只读 / 红色档位命中即直接回
	// 拒绝回执——不转发服务器（本机是策略权威，网页不可改本机硬策略）。
	risk, reasons, denyMsg, denyReason := m.evaluateLocalPolicy(ask.ToolName, ask.Input)
	if denyMsg != "" {
		if err := sess.proc.RespondPermission(ask.RequestID, permissionReply{
			Allow:   false,
			Message: denyMsg,
		}); err != nil {
			m.cfg.Log.Warn("failed to write local deny control_response", "row_id", sess.rowID, "err", err)
		}
		m.cfg.Audit.Record(AuditEntry{
			Action:       "policy.denied",
			Tool:         ask.ToolName,
			Risk:         risk,
			Decision:     "deny",
			Reason:       denyReason,
			SessionRowID: sess.rowID,
		})
		// 票 27：本机就地拒绝也要在远程对话里留痕——否则用户只看到一条
		// 工具报错，不知道是本机策略挡下的。文本契约只增不改。
		m.appendSystemNote(sess, fmt.Sprintf("本机安全策略已拒绝：%s（%s）", ask.ToolName, denyReason))
		return
	}
	// 票 28：“本对话内不再询问”的已放行工具。本机策略门已在上面先跑
	// （deny 规则 / observe 只读 / strict 或 red=deny 命中即拒绝），所以
	// 这里只剩“可放行”的调用。红色仍然转发审批——记忆只覆盖黄/绿，高
	// 风险每次都要人看见；黄/绿由代理直接放行，不转发服务器（零往返）。
	if m.remembered.has(sess.rowID, ask.ToolName) && risk != RiskRed {
		if err := sess.proc.RespondPermission(ask.RequestID, permissionReply{
			Allow:        true,
			UpdatedInput: ask.Input,
		}); err != nil {
			m.cfg.Log.Warn("failed to write remembered allow control_response", "row_id", sess.rowID, "err", err)
		}
		m.cfg.Audit.Record(AuditEntry{
			Action:       "permission.auto_allowed",
			SessionRowID: sess.rowID,
			Tool:         ask.ToolName,
			Risk:         risk,
			Decision:     agentserver.PermissionDecisionAllow,
			Reason:       "remembered",
		})
		return
	}
	// 放行：请求帧带本机判定的 risk / risk_reasons（服务器与网页只展示）。
	// 票 24（方向 2）：用本机身份密钥对挑战签名——客户端用配对时留下的
	// proxy_pubkey 验签，伪造审批卡/被盗代理 Token 的假卡在此暴露。
	challenge := m.newApprovalChallenge(ask.ToolUseID, rowID, ask.ToolName, ask.Input, risk)
	m.cfg.Audit.Record(AuditEntry{
		Action:       "permission.request",
		SessionRowID: sess.rowID,
		Tool:         ask.ToolName,
		Risk:         risk,
	})
	askFrame := agentserver.Frame{
		Type:            agentserver.FramePermissionRequest,
		SessionRowID:    rowID,
		ClaudeSessionID: claudeSID,
		ToolUseID:       ask.ToolUseID,
		ToolName:        ask.ToolName,
		ToolInput:       ask.Input,
		Risk:            risk,
		RiskReasons:     reasons,
	}
	askFrame.Nonce, askFrame.ExpiresAt, askFrame.ProxyFP, askFrame.ProxySig = challenge.nonce, challenge.expiresAt, challenge.proxyFP, challenge.proxySig
	m.SendFrame(askFrame)
	select {
	case decision := <-wait:
		allow := decision.Decision == agentserver.PermissionDecisionAllow
		// 票 24（工具门）：allow 决策按 require_signed 档位验批准证明。
		// 失败 → 回给 claude 的恒是 deny（附言“未通过本机签名验证，已拒
		// 绝”），本机审计 invalid_approval，并回 error 帧让服务器发安全提醒。
		if allow {
			if reason := m.verifyApproval(decision, challenge, ask, risk); reason != "" {
				allow = false
				decision.Message = approvalRejectMessage
				decision.UpdatedInput = nil
				decision.Interrupt = false
				m.sessionError(decision, reason)
				// 票 27：验签失败的批准在对话里留一行说明（文本契约只增不改）。
				m.appendSystemNote(sess, fmt.Sprintf("批准未通过本机签名验证，已拒绝：%s", ask.ToolName))
			}
		}
		// 票 28：验证通过后的 allow 才写入“本对话内不再询问”的记忆（验签
		// 失败时上面的分支已把 allow 置 false——失败绝不记忆）。
		if allow && decision.RememberTool {
			m.remembered.add(sess.rowID, ask.ToolName)
			m.cfg.Audit.Record(AuditEntry{
				Action:       "permission.remembered",
				SessionRowID: sess.rowID,
				ClientIP:     decision.ClientIP,
				Tool:         ask.ToolName,
				Risk:         risk,
			})
		}
		m.cfg.Audit.Record(AuditEntry{
			Action:       "permission.decision",
			SessionRowID: sess.rowID,
			ClientIP:     decision.ClientIP,
			Tool:         ask.ToolName,
			Decision:     permissionDecisionLabel(allow, decision),
			Reason:       decisionReasonOf(decision),
			RememberTool: decision.RememberTool,
		})
		err := sess.proc.RespondPermission(ask.RequestID, permissionReply{
			Allow:        allow,
			Message:      decision.Message,
			UpdatedInput: decision.UpdatedInput,
		})
		if err != nil {
			m.cfg.Log.Warn("failed to write control_response", "row_id", sess.rowID, "err", err)
		}
		if decision.Interrupt {
			// deny_interrupt（spec 3.7）：先回执 deny，再补发 interrupt 控制帧
			// 打断当前轮——拒绝并停止由 web 决策表达。票 39：这也是代理侧发
			// 起的打断，打断痕迹与收尾 result 走“已停止”证据链（见
			// stopmarker.go）。
			m.requestStop(sess)
			if err := sess.proc.Interrupt(); err != nil {
				m.cfg.Log.Warn("failed to interrupt after deny_interrupt", "row_id", sess.rowID, "err", err)
			}
		}
	case <-sess.proc.Wait():
		// 进程先退出（崩溃/stop 后跑完退出）：没有可回执的对象，
		// 等待表项由 defer 清理，服务器侧请求行已按超时/决策终态。
	}
}

// toIncomingLocked 把上传消息折成协议消息（带批内序号与 created_at）。
// 调用方已持 m.mu。
func (m *SessionManager) toIncomingLocked(msgs []uploadMessage) []agentserver.IncomingMessage {
	if len(msgs) == 0 {
		return nil
	}
	now := m.cfg.Clock.Now()
	out := make([]agentserver.IncomingMessage, 0, len(msgs))
	for _, msg := range msgs {
		m.msgSeqCounter++
		out = append(out, agentserver.IncomingMessage{
			Role:        msg.Role,
			ContentType: msg.ContentType,
			Text:        msg.Text,
			Seq:         m.msgSeqCounter,
			CreatedAt:   uploadTime(now),
			UUID:        msg.UUID,
		})
	}
	return out
}

// maxAppendFrameBytes 是单帧 messages.append 的序列化字节预算（票 43，spec
// 决策 50）：一轮长回答、整份历史回填都可能远超服务端认证前的读上限——代理
// 不再发无界帧。单条消息自身超预算时独占一帧（无法再拆）。
const maxAppendFrameBytes = 256 << 10

// appendFrameOverhead 是帧级字段（type/seq/claude_session_id 与 JSON 骨架）
// 的余量：逐条按 json.Marshal 计量消息体，再加上它作为一帧的估算体积。
const appendFrameOverhead = 1 << 10

// chunkAppendBatch 按字节预算把一批上传消息折成若干帧的消息段（票 43）：
// 顺序不变；单条超预算的消息独占一帧。批量很小（含空批量）时只出一段
// （空批量不出段——调用方不必先判空）。
func chunkAppendBatch(batch []agentserver.IncomingMessage) [][]agentserver.IncomingMessage {
	if len(batch) == 0 {
		return nil
	}
	var out [][]agentserver.IncomingMessage
	var cur []agentserver.IncomingMessage
	size := appendFrameOverhead
	for _, msg := range batch {
		n := len(msg.Text) + 256 // 单条消息的字段（role/content_type/seq/...）余量
		if raw, err := json.Marshal(msg); err == nil {
			n = len(raw)
		}
		if len(cur) > 0 && size+n > maxAppendFrameBytes {
			out = append(out, cur)
			cur = nil
			size = appendFrameOverhead
		}
		cur = append(cur, msg)
		size += n
		if size > maxAppendFrameBytes {
			// 单条自身就超预算：独占一帧，下一条另起。
			out = append(out, cur)
			cur = nil
			size = appendFrameOverhead
		}
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// sendAppend 上传一批消息（messages.append 的 claude_session_id 是行 ID，
// 票 01 契约）。票 43：按字节预算分帧——历史回填、每轮合帧与监视上传都走
// 这一个出口，分帧只在出口做一次，各调用方无需各改各的。
func (m *SessionManager) sendAppend(rowID string, batch []agentserver.IncomingMessage) {
	for _, chunk := range chunkAppendBatch(batch) {
		m.SendFrame(agentserver.Frame{
			Type:            agentserver.FrameMessagesAppend,
			ClaudeSessionID: rowID,
			Messages:        chunk,
		})
	}
}

// appendSystemNote 立即上传一条 role=system 的对话说明（票 27）：本机策略
// 拒绝与验签失败的批准走既有 messages.append 路径，远程对话里看得到为什么
// 工具没执行。与轮次批量分开走（不经 sess.batch）：这是即时事件，不该等
// 下一个轮边界。批内序号由 msgSeqCounter 锁内分配（与 toIncomingLocked
// 同一来源）；SendFrame 的出站队列是并发安全的。
func (m *SessionManager) appendSystemNote(sess *managedSession, text string) {
	m.mu.Lock()
	m.msgSeqCounter++
	seq := m.msgSeqCounter
	now := m.cfg.Clock.Now()
	m.mu.Unlock()
	m.sendAppend(sess.rowID, []agentserver.IncomingMessage{{
		Role:        "system",
		ContentType: "text",
		Text:        text,
		Seq:         seq,
		CreatedAt:   uploadTime(now),
	}})
}

// reportState 上报会话状态（代理→服务器的 session.state）。
func (m *SessionManager) reportState(sess *managedSession, state sessionState) {
	m.mu.Lock()
	rowID := sess.rowID
	sid := sess.claudeSID
	m.mu.Unlock()
	m.reportStateByID(rowID, sid, state)
}

// reportStateByID 按行与会话键上报状态。
func (m *SessionManager) reportStateByID(rowID, claudeSID, state sessionState) {
	m.SendFrame(agentserver.Frame{
		Type:            agentserver.FrameSessionState,
		SessionRowID:    rowID,
		ClaudeSessionID: claudeSID,
		State:           state,
	})
}

// finishSession 会话收尾：进程退出（stdin 关闭/崩溃）→ 冲洗批量 → 上报
// exited → 释放本地句柄（web 可 resume 重新 spawn）。
func (m *SessionManager) finishSession(sess *managedSession) {
	m.mu.Lock()
	rowID := sess.rowID
	claudeSID := sess.claudeSID
	batch := sess.batch
	sess.batch = nil
	// 票 75：退场定性在锁内取走（空闲退场的 exited 随帧带 reason=idle）。
	exitReason := sess.exitReason
	// 票 58：切换模型引起的收尾不是“对话结束”——不删会话、不清“本对话内
	// 不再询问”（换模型不是用户结束对话）、不上报 exited；冲洗批量后带
	// 最新 pending 取值原地重启（session_model.go）。
	if plan := sess.relaunch; plan != nil {
		oldProc := sess.proc
		sess.relaunch = nil
		sess.state = stateSpawning
		m.mu.Unlock()
		if len(batch) > 0 {
			m.sendAppend(rowID, batch)
		}
		m.relaunchSession(sess, plan, oldProc)
		return
	}
	sess.state = stateExited
	// 票 39 标记卫生：进程退出即清（请求与证据一并）——没生效的停止不得
	// 残留（同一行续开是新会话对象，标记本就不跨进程，这里的复位是防御性
	// 的：收尾批次若在退出后冲洗，形态已在 handleEvent 定死）。
	sess.stopRequested = false
	sess.stopMarkerSeen = false
	// 票 75 审查：只摘除自己——排空上限把收尾拖到自动续开之后时，迟到的
	// 收尾不得删掉/压制同行的后继会话（行状态归后继，退出也不由它上报）。
	succeeded := m.sessions[rowID] != sess
	if !succeeded {
		delete(m.sessions, rowID)
	}
	m.mu.Unlock()
	// 票 28：对话结束（进程退出且没有紧接着续开）→“本对话内不再询问”的
	// 记忆自动失效；同一行再次续开会重新询问。
	m.remembered.clear(rowID)
	if len(batch) > 0 {
		m.sendAppend(rowID, batch)
	}
	if succeeded {
		return
	}
	m.reportExited(rowID, claudeSID, exitReason)
}

// reportExited 上报进程退出（票 75 起 reason 可选）：空闲退场带
// reason=idle（服务器把行收敛 idle 而不是 ended）；缺省与老语义一致（用户
// 结束/崩溃等，行收敛 ended），不带 reason 字段。
func (m *SessionManager) reportExited(rowID, claudeSID, reason string) {
	m.SendFrame(agentserver.Frame{
		Type:            agentserver.FrameSessionState,
		SessionRowID:    rowID,
		ClaudeSessionID: claudeSID,
		State:           stateExited,
		Reason:          reason,
	})
}

// AnnounceStates 在（重）连接认证通过后重报全部会话状态：断线期间服务器
// 侧的行状态被下线回调标成 ended，重连后以本地实际状态纠正（最终一致）。
func (m *SessionManager) AnnounceStates() {
	m.mu.Lock()
	type snap struct {
		rowID string
		sid   string
		state sessionState
	}
	snaps := make([]snap, 0, len(m.sessions))
	for _, sess := range m.sessions {
		snaps = append(snaps, snap{rowID: sess.rowID, sid: sess.claudeSID, state: sess.state})
	}
	m.mu.Unlock()
	for _, s := range snaps {
		m.reportStateByID(s.rowID, s.sid, s.state)
	}
}

// Shutdown 优雅关闭：每会话 interrupt + 关 stdin（当前轮跑完退出），
// grace 到点强杀。Windows 上 Kill 走 TerminateProcess。transcript 监视协
// 程一并取消（票 33：关闭不等退出宽限自然到期）。
func (m *SessionManager) Shutdown(grace time.Duration) {
	if m.watchCancel != nil {
		m.watchCancel()
	}
	m.mu.Lock()
	procs := make([]*claudeProcess, 0, len(m.sessions))
	for _, sess := range m.sessions {
		// 白盒登记的条目会话可能没有进程（测试辅助）：跳过。
		if sess.proc != nil {
			procs = append(procs, sess.proc)
		}
	}
	m.mu.Unlock()
	for _, p := range procs {
		_ = p.Interrupt()
		_ = p.CloseStdin()
	}
	deadline := time.After(grace)
	for _, p := range procs {
		select {
		case <-p.Wait():
		case <-deadline:
			_ = p.Kill()
		}
	}
}

// —— 本机安全策略（票 23） ——

// auditActionOf 把指令帧型折成审计动作封闭词汇（票 23）。
func auditActionOf(frameType string) string {
	switch frameType {
	case agentserver.FrameSessionStart:
		return "session.start"
	case agentserver.FrameSessionResume:
		return "session.resume"
	case agentserver.FrameMessageSend:
		return "message.send"
	case agentserver.FrameSessionStop:
		return "session.stop"
	case agentserver.FrameSessionInterrupt:
		return "session.interrupt"
	case agentserver.FrameSessionSetModel:
		return "session.set_model"
	case agentserver.FrameInstructionInterject:
		return "instruction.interject"
	default:
		return frameType
	}
}

// remoteGateIP 取指令帧上的来源 IP（服务器透传，票 23）。
func remoteGateIP(frame agentserver.Frame) string {
	return frame.ClientIP
}

// remoteGateCode 是远程指令的入口门（票 23）：mode=off 拒绝一切远程指令
// （错误码 mode_off）；急停哨兵激活回 agent_paused；滑动窗口超限回
// rate_limited。返回空串=放行（此时已计一次滑动窗口并落审计）。
func (m *SessionManager) remoteGateCode(frame agentserver.Frame) string {
	// 急停哨兵在每次指令到达时即时复核（1s 轮询之外的感知点）。取返回值
	// 而不是读 m.paused：PauseCheck 内部持锁置位，这里的读若在锁外就是与
	// WatchPause 轮询协程的数据竞争（-race 抓不到低频协程，但不成立就是
	// 不成立）；返回值本身就是锁内算好的活跃布尔，零额外加锁。
	paused := m.PauseCheck()
	if m.cfg.Security.Mode == SecurityModeOff {
		return "mode_off"
	}
	if paused {
		return "agent_paused"
	}
	if !m.allowMessageRate() {
		return "rate_limited"
	}
	// 票 24 入口门（require_signed=all）：未配对/无签名/篡改/重放/过期/
	// 跨代理一律拒绝。失败审计在 verifyCommandAuth 里落（细分原因 Detail）。
	if code := m.verifyCommandAuth(frame); code != "" {
		m.cfg.Audit.Record(AuditEntry{
			Action:   auditActionOf(frame.Type),
			Reason:   code,
			ClientIP: remoteGateIP(frame),
		})
		return code
	}
	m.cfg.Audit.Record(AuditEntry{
		Action:       auditActionOf(frame.Type),
		SessionRowID: frame.SessionRowID,
		ClientIP:     remoteGateIP(frame),
	})
	return ""
}

// allowMessageRate 滑动窗口限额（票 23）：最近一小时内的 start/send 计数，
// 超过 max_messages_per_hour 拒绝；负数关闭（测试逃生门）。调用方保证已
// 持锁或单协程调用（HandleCommand 读循环串行）。
func (m *SessionManager) allowMessageRate() bool {
	if m.cfg.Security.MaxMessagesPerHour < 0 {
		return true
	}
	now := m.cfg.Clock.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := m.msgTimes[:0]
	for _, ts := range m.msgTimes {
		if now.Sub(ts) < time.Hour {
			keep = append(keep, ts)
		}
	}
	m.msgTimes = keep
	if len(m.msgTimes) >= m.cfg.Security.MaxMessagesPerHour {
		return false
	}
	m.msgTimes = append(m.msgTimes, now)
	return true
}

// PauseCheck 复核急停哨兵（票 23）：哨兵新出现（false→true）时打断全部
// 运行中的会话并落审计；哨兵清除即解除（被打断的会话由 claude 吐 result
// 收尾，状态照常收敛）。票 27 起状态切换（任一方向）额外经 OnPauseChange
// 通知上层立即重发 whitelist.announce（paused 字段）。
func (m *SessionManager) PauseCheck() bool {
	active := PauseActive(m.cfg.Security.PauseFile)
	m.mu.Lock()
	was := m.paused
	m.paused = active
	var procs []*claudeProcess
	if active && !was {
		for _, sess := range m.sessions {
			if sess.proc != nil && sess.state != stateExited {
				procs = collectPauseProcs(procs, sess)
				// 票 39：急停也是代理侧发起的打断——running/spawning 轮置位请
				// 求标记，打断痕迹与收尾 result 走“已停止”证据链（见
				// stopmarker.go）。
				m.requestStopLocked(sess)
			}
		}
		m.cfg.Audit.Record(AuditEntry{
			Action: "pause.activated",
			Reason: "pause_file",
		})
	}
	m.mu.Unlock()
	for _, p := range procs {
		if err := p.Interrupt(); err != nil {
			m.cfg.Log.Warn("failed to interrupt claude on pause", "err", err)
		}
	}
	// 票 27：状态切换（任一方向）后立即通知上层重发 announce——网页的
	// “已暂停”与禁用发送据此自动出现/解除，不靠下一次别的上报。
	if active != was && m.cfg.OnPauseChange != nil {
		m.cfg.OnPauseChange(active)
	}
	return active
}

// collectPauseProcs 收集一次打断所需的进程引用（不可变式追加，避免在
// 管理器锁内调用进程方法）。
func collectPauseProcs(procs []*claudeProcess, sess *managedSession) []*claudeProcess {
	return append(procs, sess.proc)
}

// WatchPause 轻量轮询急停哨兵（票 23）：默认 1s，ctx 取消即退出。察觉
// 哨兵出现时 PauseCheck 已打断会话，这里只负责周期复核。
func (m *SessionManager) WatchPause(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			m.PauseCheck()
		}
	}
}

// evaluateLocalPolicy 是一次工具调用的本机策略判定（票 23）：返回
// (risk, reasons, denyMessage, denyReason)。denyMessage 非空=本机直接拒绝
// （不转发服务器）：
//  1. deny 规则（工具名全量或命令/输入子串）→ “被本机安全策略拒绝”
//  2. observe 模式且工具非只读 → “当前为只读模式”
//  3. 红色且（strict 或 red=deny）→ “本机策略禁止高风险操作”
//
// 顺序即权威顺序：deny 规则是显式清单，优先于档位判定。
func (m *SessionManager) evaluateLocalPolicy(toolName string, input json.RawMessage) (string, []string, string, string) {
	sec := m.cfg.Security
	for _, rule := range sec.Deny {
		if denyHit(rule, toolName, input) {
			return RiskRed, []string{"deny_rule"}, "被本机安全策略拒绝", "deny_rule"
		}
	}
	risk, reasons := ClassifyRisk(toolName, input, m.cfg.Folders, sec.MCP)
	if sec.Mode == SecurityModeObserve && !readOnlyTools[toolName] {
		return risk, reasons, "当前为只读模式", "observe_readonly"
	}
	if risk == RiskRed && (sec.Mode == SecurityModeStrict || sec.Red == SecurityRedDeny) {
		return risk, reasons, "本机策略禁止高风险操作", "red_denied"
	}
	return risk, reasons, "", ""
}

// decisionReasonOf 折一条决策的审计原因（票 23）：附言/打断标记进 reason，
// 便于“回到电脑看我不在时发生了什么”。
func decisionReasonOf(decision agentserver.Frame) string {
	switch {
	case decision.Interrupt:
		return "deny_interrupt"
	case decision.Message != "":
		return decision.Message
	default:
		return decision.Decision
	}
}
