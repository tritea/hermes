// 连接处理与同 IP 未认证会计（票 01）：BeginUnauth 是传输层升级前必须
// 拿到的名额；HandleConnection 跑首帧认证与认证后的帧循环。
package agentserver

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/services/notices"
)

// Config 是构造参数。Clock、Tokens、Store、Feed、Tx 必填；Log 允许为 nil
// （用 slog.Default()）。AuthTimeout 与 MaxUnauthPerIP 遵循 ADR-0013 默认
// （30 秒、5 条），非正数回默认——测试注入更小的值。Sessions 与 States
// 是票 02 指令通道的会话行依赖；Permissions 是票 03 权限转发的请求审批域
// 桥接；缺省（nil）时对应业务处理报错、入站帧忽略——只有最小装配的单元
// 测试会缺省，生产装配恒有。
type Config struct {
	Clock          clock.Clock
	Tokens         AgentTokenVerifier
	Store          MessageStore
	Feed           FeedAppender
	Tx             Transactor
	Log            *slog.Logger
	AuthTimeout    time.Duration
	MaxUnauthPerIP int
	Sessions       AgentSessionReader
	States         SessionStateWriter
	Permissions    PermissionAwaiter
	// 票 05b 的远程入口依赖：AgentTokens 是代理 Token 行的属主反查与面板
	// 列表；SessionAdmin 是会话行的新建、按会话键反查与批量聚合查询。
	AgentTokens  AgentTokenReader
	SessionAdmin AgentSessionAdmin
	// ResumableTimeout 是等待代理回报可续开列表的上限（0 用默认 10 秒）。
	ResumableTimeout time.Duration
	// 票 06 的一轮结束提醒依赖：Notices 创建 turn_finished 提醒（与 ingest
	// 的 NoticeCoordinator 同一范式，直接引用 notices 的输入类型）；Messages
	// 取会话最后一条 assistant 文本作正文。任一缺省时只跳过提醒，不影响
	// session.state 的状态更新。
	Notices  TurnNoticeWriter
	Messages AgentMessageReader
	// 票 14 的一轮结束提醒抑制：TurnIdleSettings 读属主的在场阈值
	// （turn_notice_idle_minutes），由 services/settings.Service 实现——
	// 接口定义在使用方，不让 agentserver 直连设置域的仓储。缺省（nil，
	// 最小装配）按 0（全部提醒）处理：宁多勿漏。
	TurnIdleSettings TurnIdleSettingsReader
	// Bus 是进程内事件总线（票 07，pkg/realtime）：messages.delta 校验通过
	// 后经它发布 agent.delta（bus-only，不落 user_events）。缺省（nil，
	// 最小装配）时不发布——实时增量是易失信号，丢弃无害。
	Bus *realtime.Bus
	// PairTimeout 是等待代理回 pair.result 的上限（票 24，0 用默认 15 秒）。
	PairTimeout time.Duration
	// SecurityAlerts 是安全提醒的写入能力（票 24，可选）：代理回
	// invalid_signature / invalid_approval 错误帧时尽力而为地发一条提醒；
	// 缺省（nil）只记日志。
	SecurityAlerts SecurityAlertWriter
	// 票 54 实时图片：Images 是占位消息的读取能力（agentmessage.Store）；
	// 四个超时 0 用默认（15s/15s/5min/30s）——测试注入更小的值。
	Images                 ImageStore
	ImageFirstChunkTimeout time.Duration
	ImageChunkIdleTimeout  time.Duration
	ImageMaxDuration       time.Duration
	ImageChunkWriteTimeout time.Duration
	// ModelSwitchTimeout 是等待代理回 session.model_result 的上限（票 58，
	// 0 用 DefaultModelSwitchTimeout = 10 秒）。
	ModelSwitchTimeout time.Duration
	// 票 67 的插话依赖：Instructions 是指令入队能力（往返验签通过后才入
	// 队）；Audit 是审计写入能力（instruction.created）；InterjectTimeout
	// 是等待代理回 instruction.result 的上限（0 用 DefaultInterjectTimeout
	// = 15 秒）。Instructions 或 Audit 缺省（最小装配）时插话报 internal。
	Instructions     InstructionCreator
	Audit            AuditWriter
	InterjectTimeout time.Duration
	// 票 73 的统一发话选路依赖：Conversations 读对话的“谁在驱动”（由
	// services/sessions.Service 的 ConversationOf 实现，接口定义在 say.go）。
	// 缺省（最小装配的单测）时 Say 报 internal，不影响其他业务。
	Conversations ConversationReader
}

// InstructionCreator 是指令的入队能力（票 67，接口定义在使用方），由
// services/instructions.Service 实现。插话固定 on_stop=true、on_prompt=false
// （ADR-0008 的"下一轮结束"送达）；票 69 起代理回 delivered_via=inbox 时改调
// CreateDeliveredViaInbox 直接建已送达的指令（立即送达，见 interject.go）。
type InstructionCreator interface {
	CreateWithDelivery(ctx context.Context, userID, sessionID, body, via string, onStop, onPrompt bool) (*model.Instruction, error)
	// CreateDeliveredViaInbox 立即送达的建行（票 69）：status=delivered、
	// delivered_via=inbox、delivered_event_id 为空、on_stop=true；来源 web。
	CreateDeliveredViaInbox(ctx context.Context, userID, sessionID, body string) (*model.Instruction, error)
}

// AuditWriter 是审计日志的写入能力（票 67，接口定义在使用方），由
// repository/audit.Store 实现。动作词汇见 model.Audit*（本票写
// instruction.created，词汇早已存在、自本票起写入）。
type AuditWriter interface {
	Create(ctx context.Context, entry *model.AuditEntry) error
}

// SecurityAlertWriter 是安全提醒的创建能力（票 24，接口定义在使用方），
// 由 services/notices.Service 实现。缺省（nil，最小装配）时只记日志。
type SecurityAlertWriter interface {
	CreateSecurityAlert(ctx context.Context, userID, kind, body string) error
}

// TurnNoticeWriter 是一轮结束提醒的创建能力，由 services/notices.Service
// 实现（接口定义在使用方）。缺省时（最小装配）跳过提醒。
type TurnNoticeWriter interface {
	CreateTurnFinished(ctx context.Context, in notices.TurnFinishedInput) (*model.Notice, error)
}

// AgentMessageReader 是代理消息的读取能力，由 repository/agentmessage.Store
// 实现（接口定义在使用方）。会话参数是会话行 ID（agent_messages.
// claude_session_id 的语义，与 messages.append 一致）。LatestAssistantText
// 供票 06 的提醒正文；LastUserMessageAt 供票 14 的在场判定。
type AgentMessageReader interface {
	LatestAssistantText(ctx context.Context, userID, claudeSessionID string) (string, error)
	LastUserMessageAt(ctx context.Context, userID, claudeSessionID string) (*time.Time, error)
}

// TurnIdleSettingsReader 是一轮结束提醒在场阈值的读取能力（票 14），由
// services/settings.Service 实现（接口定义在使用方，不跨域直连仓储）。
// 缺省（nil，最小装配）时按 0（全部提醒）处理——宁多勿漏。
type TurnIdleSettingsReader interface {
	TurnNoticeIdleMinutes(ctx context.Context, userID string) (int, error)
}

// Service 是代理通道域服务：连接注册表、同 IP 未认证会计与连接处理。
type Service struct {
	clock       clock.Clock
	tokens      AgentTokenVerifier
	store       MessageStore
	feed        FeedAppender
	tx          Transactor
	log         *slog.Logger
	authTimeout time.Duration
	maxUnauth   int
	registry    *Registry
	// sessions/states 是指令通道的会话行读取与状态写入（票 02）。
	sessions AgentSessionReader
	states   SessionStateWriter
	// permissions 是请求审批域的桥接（票 03）：permission.request 落请求行
	// 并等待决策；nil 时权限帧按未知帧处理。
	permissions PermissionAwaiter
	// 票 06：一轮结束提醒的创建与正文读取（缺省时只跳过提醒）。
	notices  TurnNoticeWriter
	messages AgentMessageReader
	// 票 14：在场阈值的读取（缺省时按 0 = 全部提醒处理：宁多勿漏）。
	turnIdleSettings TurnIdleSettingsReader
	// bus 是进程内事件总线（票 07）：messages.delta 发布 agent.delta 用；
	// nil（最小装配）时不发布——增量是易失信号，丢弃无害。
	bus *realtime.Bus
	// pendingDecisions 是各 Token 离线期间排队的决策回执（票 03）：下发
	// 失败进队，重连登记（online 回调）时冲掉——回执不能丢（丢了 claude
	// 挂死在 can_use_tool 上）。
	pendingMu        sync.Mutex
	pendingDecisions map[string][]Frame
	// 票 05b：代理 Token 行与远程会话行的读写依赖（缺省时远程入口报 500）。
	agentTokens  AgentTokenReader
	sessionAdmin AgentSessionAdmin
	// 可续开查询的等待表（票 05b）：request_id → 一次性投递通道。超时、
	// HTTP 客户端断开与报告迟到三条路径都要清理，否则 map 泄漏。
	resumableMu      sync.Mutex
	pendingResumable map[string]chan resumablePage
	resumableTimeout time.Duration
	// 票 68：可续开扫描的内存快照（按 tokenID|folder|subtree，保留最近 20
	// 个目录，重启即清）：代理离线时回最后一次成功扫描并标 stale。
	resumableSnapshotMu    sync.Mutex
	resumableSnapshots     map[string]resumableSnapshot
	resumableSnapshotOrder []string
	// 子目录查询的等待表（票 12）：与可续开查询同一模式（request_id →
	// 一次性投递通道，超时/断开/投递三条路径都要清理）。等待上限与可续开
	// 查询共用一个配置值（本地磁盘操作，口径一致）。
	dirMu       sync.Mutex
	pendingDirs map[string]chan dirsPage
	// 目录索引查询的等待表（票 43 增补）：与可续开/子目录查询同一模式。
	folderMu       sync.Mutex
	pendingFolders map[string]chan []FolderInfo
	// announced 是各 Token 上报的白名单登记（票 02，announce.go）：票 36 起
	// 下线不删除——登记降级为“最后已知快照”（LastAnnounced 读，网页指纹/
	// 档位展示与签名态用），门禁读法（Announced）只认当前连接的上报。
	annMu     sync.Mutex
	announced map[string]announcedEntry
	// 票 68：whitelist.announce 成功登记后的回调（按助手令牌在白名单快照
	// 首次到位后补一轮）；在独立协程里跑并 recover 恐慌，不阻塞读循环。
	announceHookMu sync.RWMutex
	announceHook   func(tok model.APIToken)
	// 票 24：配对等待表（request_id → 一次性投递通道）与已配对设备登记
	// （连接级生命周期，下线清除——重连后代理重报）。
	pairMu        sync.Mutex
	pendingPair   map[string]chan Frame
	pairTimeout   time.Duration
	deviceMu      sync.Mutex
	deviceReports map[string][]PairedDeviceView
	// 票 24：安全提醒写入缝（缺省只记日志）。
	securityAlerts SecurityAlertWriter
	// unauth 是同 IP 未认证连接的计数（ADR-0013：上限 5）。只计“已升级
	// 未认证”的连接：认证后的连接不占未认证名额，对端断开即释放。
	unauth   map[string]int
	unauthMu sync.Mutex
	// 票 54：取图等待表（request_id → waiter）与并发名额池。超时、网页断
	// 开、代理下线与投递四条路径都要清理，否则 map 泄漏。
	images        ImageStore
	imageMu       sync.Mutex
	pendingImages map[string]*imageWaiter
	imageLimits   *imageLimits
	// 票 54 的四个取图超时（末位是单块写出的截止，审查 #3）。
	imageFirstChunkTimeout time.Duration
	imageChunkIdleTimeout  time.Duration
	imageMaxDuration       time.Duration
	imageChunkWriteTimeout time.Duration
	// 票 58：切换模型的等待表（按会话行 ID 互斥，一行同时只允许一个在途
	// 切换）与等待上限。超时、代理下线、错误帧与应答四条路径都要清理。
	switchMu           sync.Mutex
	pendingSwitches    map[string]*modelSwitchWaiter
	modelSwitchTimeout time.Duration
	// 票 67：插话的等待表（按本机行 ID 互斥，一行同时只允许一条在途）与
	// 等待上限。超时、代理下线、错误帧与应答四条路径都要清理。
	// instructions/audit 是入队与审计依赖（缺省只出现在最小装配的单测里）。
	interjectMu       sync.Mutex
	pendingInterjects map[string]*interjectWaiter
	interjectTimeout  time.Duration
	instructions      InstructionCreator
	audit             AuditWriter
	// 票 73：统一发话的对话读取依赖（缺省时 Say 报 internal）。
	conversations ConversationReader
}

// New 按配置构造服务。AuthTimeout/MaxUnauthPerIP 非正数时取默认值。
func New(cfg Config) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	authTimeout := cfg.AuthTimeout
	if authTimeout <= 0 {
		authTimeout = DefaultAuthTimeout
	}
	resumableTimeout := cfg.ResumableTimeout
	if resumableTimeout <= 0 {
		resumableTimeout = DefaultResumableTimeout
	}
	pairTimeout := cfg.PairTimeout
	modelSwitchTimeout := cfg.ModelSwitchTimeout
	if modelSwitchTimeout <= 0 {
		modelSwitchTimeout = DefaultModelSwitchTimeout
	}
	interjectTimeout := cfg.InterjectTimeout
	if interjectTimeout <= 0 {
		interjectTimeout = DefaultInterjectTimeout
	}
	maxUnauth := cfg.MaxUnauthPerIP
	// 下线回调：白名单登记降级为离线快照（票 36：不再整条清除，最后上报
	// 保留给网页快照/签名态）+ 把该 Token 名下未结束的会话标记结束
	// （“代理重启后 web 显示离线”，票 02 验收）。代理重连后会重新上报
	// 白名单与会话状态，最终一致；连接抖动的瞬间误标会被重连上报纠正。
	svc := &Service{
		clock:              cfg.Clock,
		tokens:             cfg.Tokens,
		store:              cfg.Store,
		feed:               cfg.Feed,
		tx:                 cfg.Tx,
		log:                cfg.Log,
		authTimeout:        authTimeout,
		maxUnauth:          maxUnauth,
		sessions:           cfg.Sessions,
		states:             cfg.States,
		permissions:        cfg.Permissions,
		notices:            cfg.Notices,
		messages:           cfg.Messages,
		turnIdleSettings:   cfg.TurnIdleSettings,
		bus:                cfg.Bus,
		agentTokens:        cfg.AgentTokens,
		sessionAdmin:       cfg.SessionAdmin,
		resumableTimeout:   resumableTimeout,
		pairTimeout:        pairTimeout,
		registry:           newRegistry(),
		pendingDecisions:   map[string][]Frame{},
		pendingResumable:   map[string]chan resumablePage{},
		resumableSnapshots: map[string]resumableSnapshot{},
		pendingDirs:        map[string]chan dirsPage{},
		pendingFolders:     map[string]chan []FolderInfo{},
		announced:          map[string]announcedEntry{},
		unauth:             map[string]int{},
		pendingPair:        map[string]chan Frame{},
		deviceReports:      map[string][]PairedDeviceView{},
		securityAlerts:     cfg.SecurityAlerts,
		images:             cfg.Images,
		pendingImages:      map[string]*imageWaiter{},
		imageLimits:        newImageLimits(),
		pendingSwitches:    map[string]*modelSwitchWaiter{},
		modelSwitchTimeout: modelSwitchTimeout,
		pendingInterjects:  map[string]*interjectWaiter{},
		interjectTimeout:   interjectTimeout,
		instructions:       cfg.Instructions,
		audit:              cfg.Audit,
		conversations:      cfg.Conversations,
	}
	if svc.imageFirstChunkTimeout = cfg.ImageFirstChunkTimeout; svc.imageFirstChunkTimeout <= 0 {
		svc.imageFirstChunkTimeout = ImageFirstChunkTimeout
	}
	if svc.imageChunkIdleTimeout = cfg.ImageChunkIdleTimeout; svc.imageChunkIdleTimeout <= 0 {
		svc.imageChunkIdleTimeout = ImageChunkIdleTimeout
	}
	if svc.imageMaxDuration = cfg.ImageMaxDuration; svc.imageMaxDuration <= 0 {
		svc.imageMaxDuration = ImageMaxDuration
	}
	if svc.imageChunkWriteTimeout = cfg.ImageChunkWriteTimeout; svc.imageChunkWriteTimeout <= 0 {
		svc.imageChunkWriteTimeout = ImageChunkWriteTimeout
	}
	if svc.pairTimeout <= 0 {
		svc.pairTimeout = DefaultPairTimeout
	}
	svc.registry.SetOfflineHook(svc.onOffline)
	// 票 03：重连登记时补投离线期间排队的决策回执（断联兜底的另一半）。
	svc.registry.SetOnlineHook(svc.flushPendingDecisions)
	// 票 27：同 Token 的新连接替换旧连接时旧连接不会触发下线回调（见
	// registry.register），在替换处补一次残留 running 对账。
	svc.registry.SetReplacedHook(svc.reconcileActiveSessions)
	return svc
}

// reconcileActiveSessions 把 Token 名下未结束的 running/waiting 行标 ended。
// 只在“旧连接被新连接替换”时触发（票 27 实测：这条路径不会走下线回调，
// 旧会话因此永远停在“正在工作”）。先标 ended 是安全的：代理认证通过后
// 立刻重报存活会话（OnConnected → AnnounceStates），活行被 session.state
// 写回 running（该路径清 ended_at），未重报的行保持 ended；idle 行走自己
// 的状态上报，不在这里动。states 缺省（最小装配）时只跳过。
func (s *Service) reconcileActiveSessions(tokenID string) {
	// 票 58：同一 Token 的新连接替换旧连接时，旧连接上的在途切换与插话不
	// 会等到应答——先失败掉，避免旧等待者污染新连接（等待者已随旧连接失
	// 效，插话与切换按同一处理）。
	s.failModelSwitches(tokenID, "agent_offline")
	s.failInterjects(tokenID, "agent_offline")
	if s.states == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := s.states.EndActiveSessionsByToken(ctx, tokenID, s.clock.Now())
	if err != nil {
		s.log.Warn("failed to reconcile active agent sessions on reconnect",
			"token_id", tokenID, "err", err)
		return
	}
	if len(rows) > 0 {
		s.log.Info("reconciled stale running agent sessions on reconnect",
			"token_id", tokenID, "rows", len(rows))
	}
}

// onOffline 在一条连接下线时跑：把白名单登记降级为离线快照（票 36：不再
// 整条删除——下线清掉 fp 会把网页签名态打回“未配对”，重启代理后窗口期
// 第一条消息裸发被 require_signed=all 拒绝），并把该 Token 名下未结束的
// 会话标记结束。States 缺省（最小装配）时只降级登记。
//
// 票 35：写库之外对每条被结束的行发布一条 agent.session_ended——前端状态
// 收敛的唯一通道是轮次信号（agent.message 等）触发的静默重拉，离线结束
// 后不再有任何轮次信号，不发事件打开中的页面会永远停在“正在工作”。无
// 活动行不发任何事件；发布失败只记日志（publishUserEvent 内部处理），
// 不影响已完成的写库。
func (s *Service) onOffline(tokenID string) {
	s.markOffline(tokenID)
	// 票 54：取图请求不等超时——该 Token 名下未结束的取图立即失败
	// （409），表项清理。放在最前：states 处理有提前 return 的路径。
	s.failPendingImages(tokenID)
	// 票 58：在途的模型切换同样立即失败（409 agent_offline），不等 10 秒。
	s.failModelSwitches(tokenID, "agent_offline")
	// 票 67：在途的插话同样立即失败（409 agent_offline），不等 15 秒。
	s.failInterjects(tokenID, "agent_offline")
	if s.states != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ended, err := s.states.EndActiveSessionsByToken(ctx, tokenID, s.clock.Now())
		if err != nil {
			s.log.Warn("failed to end active agent sessions on offline",
				"token_id", tokenID, "err", err)
			return
		}
		for _, row := range ended {
			s.publishAgentSessionEnded(ctx, row.UserID, row.ID)
		}
	}
}

// Registry 暴露连接注册表：传输层与后续工单经它查询在线代理、下发指令帧。
func (s *Service) Registry() *Registry { return s.registry }

// Online 报告某个 token 是否有在线代理连接。
func (s *Service) Online(tokenID string) bool {
	return s.registry.Online(tokenID)
}

// Send 向在线代理下发一帧；离线时返回 false（调用方决定重试或放弃）。
func (s *Service) Send(tokenID string, frame Frame) bool {
	return s.registry.Send(tokenID, frame)
}

// BeginUnauth 取一个未认证名额：超过该 IP 上限时返回 nil（传输层收到 nil
// 就拒绝升级）；否则返回释放名额的函数，重复调用安全（幂等释放一次）。
func (s *Service) BeginUnauth(ip string) func() {
	s.unauthMu.Lock()
	if s.unauth[ip] >= s.maxUnauth {
		s.unauthMu.Unlock()
		return nil
	}
	s.unauth[ip]++
	s.unauthMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.unauthMu.Lock()
			s.unauth[ip]--
			if s.unauth[ip] <= 0 {
				delete(s.unauth, ip)
			}
			s.unauthMu.Unlock()
		})
	}
}
