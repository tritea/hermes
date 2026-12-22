package app

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/pkg/geoip"
	"git.podcode.net/podcode/hermes/pkg/mail"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	"git.podcode.net/podcode/hermes/pkg/webpush"
	repository "git.podcode.net/podcode/hermes/repository"
	adminrepo "git.podcode.net/podcode/hermes/repository/admin"
	agentmessagerepo "git.podcode.net/podcode/hermes/repository/agentmessage"
	apitokenrepo "git.podcode.net/podcode/hermes/repository/apitoken"
	auditrepo "git.podcode.net/podcode/hermes/repository/audit"
	"git.podcode.net/podcode/hermes/repository/codec"
	hookeventrepo "git.podcode.net/podcode/hermes/repository/hookevent"
	instructionrepo "git.podcode.net/podcode/hermes/repository/instruction"
	noticerepo "git.podcode.net/podcode/hermes/repository/notice"
	outboxrepo "git.podcode.net/podcode/hermes/repository/outbox"
	pendingrequestrepo "git.podcode.net/podcode/hermes/repository/pendingrequest"
	pushrepo "git.podcode.net/podcode/hermes/repository/push"
	requestrepo "git.podcode.net/podcode/hermes/repository/request"
	sessionrepo "git.podcode.net/podcode/hermes/repository/session"
	userrepo "git.podcode.net/podcode/hermes/repository/user"
	userfeedrepo "git.podcode.net/podcode/hermes/repository/userfeed"
	servicesaccount "git.podcode.net/podcode/hermes/services/account"
	servicesadmin "git.podcode.net/podcode/hermes/services/admin"
	servicesagentserver "git.podcode.net/podcode/hermes/services/agentserver"
	servicesaudit "git.podcode.net/podcode/hermes/services/audit"
	servicesauth "git.podcode.net/podcode/hermes/services/auth"
	servicesingest "git.podcode.net/podcode/hermes/services/ingest"
	servicesinstructions "git.podcode.net/podcode/hermes/services/instructions"
	servicesnotices "git.podcode.net/podcode/hermes/services/notices"
	servicesnotify "git.podcode.net/podcode/hermes/services/notify"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
	servicessessions "git.podcode.net/podcode/hermes/services/sessions"
	servicessettings "git.podcode.net/podcode/hermes/services/settings"
	servicessetup "git.podcode.net/podcode/hermes/services/setup"
	servicestoken "git.podcode.net/podcode/hermes/services/token"
	servicesturns "git.podcode.net/podcode/hermes/services/turns"
	servicesuserfeed "git.podcode.net/podcode/hermes/services/userfeed"
)

// Services 是装配好的业务服务集合：装配函数只写这一份，
// cmd 与 testkit 都经它拿服务（testing.md 第 2 节）。
type Services struct {
	Account      *servicesaccount.Service
	Auth         *servicesauth.Service
	Token        *servicestoken.Service
	Ingest       *servicesingest.Service
	Requests     *servicesrequests.Service
	Instructions *servicesinstructions.Service
	Notices      *servicesnotices.Service
	Turns        *servicesturns.Service
	UserFeed     *servicesuserfeed.Service
	Settings     *servicessettings.Service
	Notify       *servicesnotify.Service
	Admin        *servicesadmin.Service
	Sessions     *servicessessions.Service
	Setup        *servicessetup.Service
	// Realtime 是进程内事件总线的唯一实例：userfeed（票 12 的写入唤醒）、
	// requests（票 07 的挂起循环）与 turns（票 11 的追问窗口循环）共用，
	// 装配层不得再建第二个。
	Realtime *realtime.Bus
	// Agents 是代理通道域服务（票 01，ADR-0013）：连接注册表经传输层的
	// WS 端点使用，消息落地与 agent.message 事件在同一事务里生效。
	Agents *servicesagentserver.Service
}

// BuildServices 装配业务服务：仓储、事务执行器、散列器、邮件渠道与
// 限流退避都只在这里拼装。deps.Mail 为 nil 时用配置的 SMTP 发信。
func BuildServices(cfg *config.Config, db *gorm.DB, deps Deps) (*Services, error) {
	if deps.Clock == nil {
		deps.Clock = newSystemClock()
	}
	hasher := crypto.NewDefaultHasher()
	// 记录级加密（票 15）：主密钥表从配置建，codec 交给带加密列的仓储。
	// 配置校验已保证密钥表与激活编号合法，这里兜一道构造错误。
	keyring, err := crypto.NewKeyring(cfg.Crypto.MasterKeys, cfg.Crypto.ActiveKey)
	if err != nil {
		return nil, fmt.Errorf("failed to build keyring: %w", err)
	}
	recordCodec := codec.New(keyring)
	// 代理消息仓储（票 01，ADR-0013）：text 列记录级加密，与请求正文同一做法。
	agentMessageStore, err := agentmessagerepo.NewStore(db, recordCodec)
	if err != nil {
		return nil, fmt.Errorf("failed to build agent message store: %w", err)
	}
	users := userrepo.NewStoreWithCodec(db, recordCodec)
	tokens := apitokenrepo.NewStore(db)
	auditRepo := auditrepo.NewStore(db)
	audits := servicesaudit.NewRecorder(auditRepo)
	tx := repository.NewTxRunner(db)
	// 管理端仓储先建：注册开关的播种与读取、SMTP 覆盖的读取都在这里。
	adminRepo := adminrepo.NewStore(db)
	baseSMTP := mail.SMTPConfig{
		Host:       cfg.Mail.SMTP.Host,
		Port:       cfg.Mail.SMTP.Port,
		Username:   cfg.Mail.SMTP.Username,
		Password:   cfg.Mail.SMTP.Password,
		From:       cfg.Mail.SMTP.From,
		Encryption: cfg.Mail.SMTP.Encryption,
	}
	// 发信走 Provider：每次发送解析 system_settings 的 SMTP 覆盖，
	// 缺项回退配置（api.md 第 13 节）。测试注入的假渠道覆盖一切。
	var sender servicesaccount.MailSender
	if deps.Mail != nil {
		sender = deps.Mail
	} else {
		sender = mail.NewProvider(baseSMTP,
			&smtpOverrideReader{admins: adminRepo, codec: recordCodec}, deps.Log)
	}
	var pushChannel servicesnotify.PushSender
	if deps.Push != nil {
		pushChannel = deps.Push
	} else {
		pushChannel = pushClient(cfg.WebPush)
	}
	// 高危操作邮箱二次验证（票 26）：配置开启但没有任何可用的发信渠道时
	// 安全降级为关闭并打 WARN——守卫依赖邮件验证码，发不出信会把用户锁死。
	stepUpEnabled := cfg.Auth.StepUp.Enabled
	if stepUpEnabled && deps.Mail == nil && cfg.Mail.SMTP.Host == "" {
		deps.Log.Warn("auth.step_up.enabled=true 但没有配置 SMTP，邮箱安全验证已安全降级为关闭")
		stepUpEnabled = false
	}
	// 异地登录地区守卫（票 25）：没有地区库（或加载失败）或没有发信渠道时
	// 安全降级为关闭并打 WARN——守卫依赖离线 IP 库与邮件验证码，缺一项
	// 就把用户锁死。测试可经 deps.GeoIP 注入内存解析器。
	regionEnabled := cfg.Auth.RegionGuard.Enabled
	geoResolver := deps.GeoIP
	if regionEnabled {
		if deps.Mail == nil && cfg.Mail.SMTP.Host == "" {
			deps.Log.Warn("auth.region_guard.enabled=true 但没有配置 SMTP，异地登录验证已安全降级为关闭")
			regionEnabled = false
		} else if geoResolver == nil {
			// 票 30：geoip_db 留空时按 /app → data/ 顺序找默认库（Docker
			// 镜像已内置）；命中即用并在启动日志写明实际路径。显式配置时
			// 原样使用，缺失交给 NewResolver 失败触发既有降级。
			geoDBPath := resolveGeoIPDBPath(
				cfg.Auth.RegionGuard.GeoIPDB, defaultGeoIPDBPaths())
			if geoDBPath != "" && cfg.Auth.RegionGuard.GeoIPDB == "" {
				deps.Log.Info("使用默认 IP 地区库", "geoip_db", geoDBPath)
			}
			resolver, err := geoip.NewResolver(geoip.Config{
				IPv4DBPath:  geoDBPath,
				IPv6DBPath:  cfg.Auth.RegionGuard.GeoIPDBV6,
				Granularity: cfg.Auth.RegionGuard.Granularity,
			})
			switch {
			case err != nil:
				deps.Log.Warn("无法加载异地登录地区库，异地登录验证已安全降级为关闭",
					"geoip_db", geoDBPath, "err", err)
				regionEnabled = false
			case geoDBPath == "":
				deps.Log.Warn("auth.region_guard.enabled=true 但未配置 geoip_db 且未找到默认地区库，异地登录验证已安全降级为关闭")
				regionEnabled = false
			default:
				geoResolver = resolver
			}
		}
	}
	if !regionEnabled {
		geoResolver = nil
	}
	authSvc := servicesauth.New(servicesauth.Config{
		Clock:      deps.Clock,
		JWTSecret:  cfg.Auth.JWTSecret,
		AccessTTL:  cfg.Auth.AccessTTL,
		RefreshTTL: cfg.Auth.RefreshTTL,
		Users:      users,
		Sessions:   users,
		Audit:      audits,
		Hasher:     hasher,
		Tx:         tx,
		Mail:       sender,
		StepUp: servicesauth.StepUpConfig{
			Enabled:        stepUpEnabled,
			UnlockTTL:      cfg.Auth.StepUp.UnlockTTL,
			CodeTTL:        cfg.Auth.StepUp.CodeTTL,
			ResendCooldown: cfg.Auth.StepUp.ResendCooldown,
			MaxAttempts:    cfg.Auth.StepUp.MaxAttempts,
			LockDuration:   cfg.Auth.StepUp.LockDuration,
		},
		RegionGuard: servicesauth.RegionGuardConfig{
			Enabled:        regionEnabled,
			CodeTTL:        cfg.Auth.RegionGuard.CodeTTL,
			ResendCooldown: cfg.Auth.RegionGuard.ResendCooldown,
			MaxAttempts:    cfg.Auth.RegionGuard.MaxAttempts,
			LockDuration:   cfg.Auth.RegionGuard.LockDuration,
		},
		GeoIP: geoResolver,
		Log:   deps.Log,
	})
	// 注册开关（票 14）：account 的注册闸门读 system_settings 行。装配层的
	// 适配器解开 account 与 admin 之间的循环（admin 需要 account 做重置
	// 邮件，account 只需要开关的读）。行在装配时播种初始值（配置的
	// registration.mode，api.md/§5）；已存在就不动，管理员的改动不被覆盖。
	// 表还不存在（未迁移的库，system-design 3.8 第 2 步会拒绝启动）时跳过：
	// 闸门读不到行按 closed，是正确的过渡状态。
	if db.Migrator().HasTable(&model.SystemSetting{}) {
		if err := adminRepo.EnsureSystemSetting(context.Background(),
			model.SystemSettingKeyRegistrationMode,
			map[string]any{"mode": cfg.Registration.Mode}, deps.Clock.Now()); err != nil {
			return nil, fmt.Errorf("failed to seed registration mode: %w", err)
		}
	}
	accountSvc := servicesaccount.New(servicesaccount.Config{
		Clock:     deps.Clock,
		PublicURL: cfg.Server.PublicURL,
		Mail:      sender,
		Users:     users,
		Gate:      registrationGate{admins: adminRepo},
		Audit:     audits,
		Hasher:    hasher,
		Tx:        tx,
		Issuer:    authSvc,
		Log:       deps.Log,
	})
	// 票 68 审查第 7 条：令牌撤销后清理其可续开扫描快照；agentSvc 在下面
	// 才构造，经闭包晚绑定。
	var onTokenRevoked func(tokenID string)
	tokenSvc := servicestoken.New(servicestoken.Config{
		Clock:     deps.Clock,
		PublicURL: cfg.Server.PublicURL,
		Tokens:    tokens,
		Users:     users,
		Settings:  users,
		Audit:     audits,
		Tx:        tx,
		OnRevoked: func(tokenID string) {
			if onTokenRevoked != nil {
				onTokenRevoked(tokenID)
			}
		},
		Log: deps.Log,
	})
	// 进程内事件总线的唯一实例：userfeed（票 12 的写入唤醒）与
	// requests（票 07 的挂起循环）共用。
	bus := realtime.NewBus()
	// 用户事件流（票 12）先建：requests 的 request.created/updated 要经
	// 它写进事件流（收件箱实时更新），装配次序上先于 requests。
	userFeedSvc := servicesuserfeed.New(servicesuserfeed.Config{
		Clock:  deps.Clock,
		Tx:     tx,
		Events: userfeedrepo.NewStore(db),
		Bus:    bus,
		Log:    deps.Log,
	})
	// 请求协调（票 07）：挂起上限三层来自 hooks 配置；等待参数按
	// 用户设置（§6 范围）读自 user_settings。
	requestStore, err := requestrepo.NewStore(db, recordCodec)
	if err != nil {
		return nil, fmt.Errorf("failed to build request store: %w", err)
	}
	// 提醒仓储先建：通知域的发送要读提醒标题（票 13 的分发源）。
	noticeStore, err := noticerepo.NewStore(db, recordCodec)
	if err != nil {
		return nil, fmt.Errorf("failed to build notice store: %w", err)
	}
	// 通知域（票 13）：出站表、推送订阅、分发渠道在这里拼装。渠道开关
	// 与订阅在入队点（requests/notices）读用，分发循环在 app.Build 启动。
	pushEnabled := cfg.WebPush.VAPIDPublicKey != "" && cfg.WebPush.VAPIDPrivateKey != ""
	notifySvc := servicesnotify.New(servicesnotify.Config{
		Clock:       deps.Clock,
		Outbox:      outboxrepo.NewStore(db),
		Settings:    users,
		Users:       users,
		Requests:    requestStore,
		Notices:     noticeStore,
		PushSubs:    pushrepo.NewStore(db),
		Mail:        sender,
		Push:        pushChannel,
		PushEnabled: pushEnabled,
		PublicURL:   cfg.Server.PublicURL,
		Audit:       audits,
		Log:         deps.Log,
	})
	requestsSvc := servicesrequests.New(servicesrequests.Config{
		Clock:         deps.Clock,
		Store:         requestStore,
		Settings:      users,
		Users:         users,
		Bus:           bus,
		Hooks:         cfg.Hooks,
		Notifications: notifySvc,
		Feed:          userFeedSvc,
		Turns:         hookeventrepo.NewStore(db),
		Log:           deps.Log,
	})
	// 指令队列（票 10）：入队、撤销、列表与三个送达点的原子认领；本地提交
	// 提示词的送达随 ingest 接入，其余两个送达点随票 11 复用 ClaimForDelivery。
	instructionStore, err := instructionrepo.NewStore(db, recordCodec)
	if err != nil {
		return nil, fmt.Errorf("failed to build instruction store: %w", err)
	}
	instructionsSvc := servicesinstructions.New(servicesinstructions.Config{
		Clock:    deps.Clock,
		Tx:       tx,
		Store:    instructionStore,
		Sessions: sessionrepo.NewStore(db),
		Settings: users,
		Feed:     userFeedSvc,
		Bus:      bus,
		Log:      deps.Log,
	})
	// 提醒域（票 11）：一轮结束的提醒创建、列表与已读标记；创建由 turns
	// 的提醒分支与 ingest 的提醒分支（票 P2-02）调用，列表与已读服务
	// transports/http 的通知接口。pending 是 permission_prompt 提醒的去重
	// 查询（票 P2-02），只读、独立于请求域的写入仓储。
	noticesSvc := servicesnotices.New(servicesnotices.Config{
		Clock:         deps.Clock,
		Tx:            tx,
		Store:         noticeStore,
		Feed:          userFeedSvc,
		Bus:           bus,
		Notifications: notifySvc,
		Pending:       pendingrequestrepo.NewStore(db),
		Sessions:      sessionrepo.NewStore(db),
		Log:           deps.Log,
	})
	// 一轮工作结束（票 11）：§3.3 决策树与追问窗口的挂起循环；followup/
	// presence 按用户设置，部署默认值来自 hooks 配置。
	turnsSvc := servicesturns.New(servicesturns.Config{
		Clock:        deps.Clock,
		Sessions:     sessionrepo.NewStore(db),
		Settings:     users,
		Instructions: instructionsSvc,
		Notices:      noticesSvc,
		Bus:          bus,
		Hooks:        cfg.Hooks,
		Log:          deps.Log,
	})
	// 票 66 方案 E：ingest 先于 agentSvc 构造，自动跟随经函数适配器晚绑定
	// 到 agentSvc.AutoFollowFromHook；闭包内判 nil，装配完成前不调用。
	var autoFollow func(ctx context.Context, userID, hookTokenID, localRowID, sessionKey, cwd string)
	ingestSvc := servicesingest.New(servicesingest.Config{
		Clock:        deps.Clock,
		Sessions:     sessionrepo.NewStore(db),
		Events:       hookeventrepo.NewStore(db),
		Requests:     requestsSvc,
		Instructions: instructionsSvc,
		Turns:        turnsSvc,
		Notices:      noticesSvc,
		FollowTrigger: servicesingest.FollowTriggerFunc(func(ctx context.Context, userID, hookTokenID, localRowID, sessionKey, cwd string) {
			if autoFollow != nil {
				autoFollow(ctx, userID, hookTokenID, localRowID, sessionKey, cwd)
			}
		}),
		// 票 68 审查第 14 条：会话新建或状态变化时发 session.updated 事件。
		Feed: userFeedSvc,
		Bus:  bus,
		Log:  deps.Log,
	})
	settingsSvc := servicessettings.New(servicessettings.Config{
		Clock: deps.Clock,
		Users: users,
		Audit: audits,
		Log:   deps.Log,
	})
	// 管理域（票 14）：用户列表、启停（ADR-0005 约束与停用级联）、额度、
	// 注册开关、审计查询与汇总统计。重置邮件复用 account 的找回流程
	// （ADR-0005：管理员不经手令牌，邮件发给用户本人）。
	adminSvc := servicesadmin.New(servicesadmin.Config{
		Clock:    deps.Clock,
		Admins:   adminRepo,
		Audits:   auditRepo,
		Users:    users,
		Tokens:   tokens,
		Requests: requestsSvc,
		Account:  accountSvc,
		Audit:    audits,
		Tx:       tx,
		Log:      deps.Log,
	})
	// 会话行仓储先建：会话视图、指令通道的行校验（agentserver 的
	// AgentSessionReader）与代理上报状态的落行（SessionStateWriter）共用
	// 同一份（票 02，ADR-0006 属主条件内建于每个方法）。
	sessionStore := sessionrepo.NewStore(db)
	// 会话视图（票 14）：列表、详情与事件时间线（只含元数据）。票 06 起
	// 另挂 pending 计数仓储：列表与详情的 pending_requests 与读视图状态
	// 校正的依据（只读查询，repository/pendingrequest）。票 68：对话读取
	// 模型依赖在线/白名单晚绑定到 agentSvc（同票 66 的做法）。
	sessionAgents := &sessionAgentState{}
	sessionsSvc := servicessessions.New(servicessessions.Config{
		Clock:         deps.Clock,
		Sessions:      sessionStore,
		Instructions:  instructionStore,
		Events:        hookeventrepo.NewStore(db),
		Pending:       pendingrequestrepo.NewStore(db),
		Messages:      agentMessageStore,
		Holds:         noticeStore,
		AgentPresence: sessionAgents,
		Tokens:        tokens,
		AgentTokens:   tokens,
		AgentFolders:  sessionAgents,
		LocalWindow:   agentMessageStore,
		LastPrompt:    agentMessageStore,
		Log:           deps.Log,
	})
	// 代理通道（票 01，ADR-0013）：WS 连接生命周期、注册表与消息落地。
	// 鉴权复用 tokenSvc 的代理半边（VerifyAgentToken）；消息与 agent.message
	// 事件在同一事务里生效（userfeed 的协作契约）。票 02 起另挂会话行依赖：
	// 指令通道的行校验与代理上报状态的落行，白名单登记随连接生命周期。
	// 票 03 起另挂请求审批域桥接：permission.request 复用现有审批流
	//（wait_seconds/超时拒绝/通知/决策 REST），等待用脱离连接的 ctx。
	agentSvc := servicesagentserver.New(servicesagentserver.Config{
		Clock:       deps.Clock,
		Tokens:      tokenSvc,
		Store:       agentMessageStore,
		Feed:        userFeedSvc,
		Tx:          tx,
		Sessions:    sessionStore,
		States:      sessionStore,
		Permissions: requestsSvc,
		// 票 06：一轮结束（running/waiting→idle）创建 turn_finished 提醒，
		// 正文取会话最后一条 assistant 文本；两者与状态更新解耦，失败只记日志。
		// 票 14：抑制判定读 turn_notice_idle_minutes——由 settings 服务实现
		//（TurnIdleSettingsReader 接口定义在 agentserver），不跨域直连仓储。
		Notices:          noticesSvc,
		Messages:         agentMessageStore,
		TurnIdleSettings: settingsSvc,
		// 票 54：实时图片的占位消息读取（agentmessage.Store；取图编排用）。
		Images:         agentMessageStore,
		Log:            deps.Log,
		AuthTimeout:    cfg.Agent.AuthTimeout,
		MaxUnauthPerIP: cfg.Agent.MaxUnauthPerIP,
		// 票 05b：代理面板/新建/续开的 Token 行与远程会话行依赖；可续开
		// 查询的等待上限来自配置（默认 10 秒）。
		AgentTokens:      tokens,
		SessionAdmin:     sessionStore,
		ResumableTimeout: cfg.Agent.ResumableTimeout,
		// 票 07：实时流式增量经总线发布（agent.delta，bus-only 不落库）。
		Bus: bus,
		// 票 67：插话的入队与审计——经远程助手往返验签通过后才调
		// instructionsSvc 入队（先于 agentSvc 构造，无循环），审计走审计仓
		// 库（instruction.created 自本票起写入）；等待上限来自配置（默认 15 秒）。
		Instructions:     instructionsSvc,
		Audit:            auditRepo,
		InterjectTimeout: cfg.Agent.InterjectTimeout,
		// 票 73：统一发话按对话读取模型的“谁在驱动”选路（sessionsSvc 先于
		// agentSvc 构造；接口 ConversationReader 定义在 agentserver 使用方）。
		Conversations: sessionsSvc,
		// 票 24：验签失败（invalid_signature / invalid_approval）发安全提醒
		// ——尽力而为，未接线时只记日志。
		SecurityAlerts: alertAdapter{svc: noticesSvc},
	})
	// 票 66 方案 E：ingest 的 FollowTrigger 晚绑定到刚才构造好的远程助手服务。
	autoFollow = agentSvc.AutoFollowFromHook
	// 票 68：会话视图的在线/白名单读法晚绑定到 agentSvc。
	sessionAgents.svc = agentSvc
	// 票 68 审查第 7 条：令牌撤销回调晚绑定到 agentSvc 的快照清理。
	onTokenRevoked = agentSvc.DropResumableSnapshots
	// 首次初始化（票 01）：管理员不存在时提供一次性初始化码、状态查询
	// 与提交接口。用户创建复用 account，登录发行复用 auth。
	setupSvc, err := servicessetup.New(servicessetup.Config{
		Clock:                   deps.Clock,
		Users:                   users,
		Settings:                adminRepo,
		Account:                 accountSvc,
		Issuer:                  authSvc,
		Codec:                   recordCodec,
		BaseSMTP:                baseSMTP,
		RegistrationModeDefault: cfg.Registration.Mode,
		CodeFromConfig:          cfg.Setup.Code,
		Log:                     deps.Log,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build setup service: %w", err)
	}
	return &Services{
		Account:      accountSvc,
		Auth:         authSvc,
		Token:        tokenSvc,
		Ingest:       ingestSvc,
		Requests:     requestsSvc,
		Instructions: instructionsSvc,
		Notices:      noticesSvc,
		Turns:        turnsSvc,
		UserFeed:     userFeedSvc,
		Settings:     settingsSvc,
		Notify:       notifySvc,
		Admin:        adminSvc,
		Sessions:     sessionsSvc,
		Agents:       agentSvc,
		Setup:        setupSvc,
		Realtime:     bus,
	}, nil
}

// registrationGate 把 system_settings 的注册开关行适配成 account 的
// RegistrationGate：invite、没有播种行与读失败都按 closed
// （失败即关：注册开关宁可多关不可多开）。
type registrationGate struct {
	admins *adminrepo.Store
}

// RegistrationOpen 报告注册是否开放。
func (g registrationGate) RegistrationOpen(ctx context.Context) (bool, error) {
	row, err := g.admins.GetSystemSetting(ctx, model.SystemSettingKeyRegistrationMode)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if row == nil {
		return false, nil
	}
	return model.RegistrationModeOf(row.Value) == model.RegistrationModeOpen, nil
}

// pushClient 按 VAPID 配置构造浏览器推送渠道：密钥不全时返回 nil
// （推送静默禁用——vapid-key 404、分发器取消推送行）。
func pushClient(cfg config.WebPushConfig) *webpush.Client {
	if cfg.VAPIDPublicKey == "" || cfg.VAPIDPrivateKey == "" {
		return nil
	}
	return webpush.NewClient(cfg.VAPIDSubject, cfg.VAPIDPublicKey, cfg.VAPIDPrivateKey)
}

// sessionAgentState 把 agentserver.Service 适配成 sessions 包的
// AgentPresence 与 AgentFolderReader（票 68）：svc 在构造 sessionsSvc
// 之后才晚绑定（agentSvc 依赖 sessions 包的令牌读取等，构造顺序在 sessions
// 之后），svc 为空期间返回离线/无白名单。
type sessionAgentState struct {
	svc *servicesagentserver.Service
}

// Online 报告某代理 Token 是否有在线连接。
func (a *sessionAgentState) Online(tokenID string) bool {
	if a.svc == nil {
		return false
	}
	return a.svc.Online(tokenID)
}

// LastFolders 取某代理 Token 最后上报的允许文件夹（离线快照）。
func (a *sessionAgentState) LastFolders(tokenID string) ([]string, bool) {
	if a.svc == nil {
		return nil, false
	}
	ann, ok := a.svc.LastAnnounced(tokenID)
	if !ok {
		return nil, false
	}
	return ann.Folders, true
}

// alertAdapter 把 notices.Service 适配成 agentserver.SecurityAlertWriter
// （接口定义在使用方——agentserver 不 import notices 的输入类型以外的东西）。
type alertAdapter struct {
	svc *servicesnotices.Service
}

// CreateSecurityAlert 实现票 24 的安全提醒写入。
func (a alertAdapter) CreateSecurityAlert(ctx context.Context, userID, kind, body string) error {
	_, err := a.svc.CreateSecurityAlert(ctx, servicesnotices.SecurityAlertInput{
		UserID: userID,
		Kind:   kind,
		Body:   body,
	})
	return err
}
