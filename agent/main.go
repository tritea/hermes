// hermes-agent 是远程代理的本地进程（票 02、ADR-0013/0014）：连 Hermes
// 服务器（WS 首帧认证），按白名单目录托管 claude 子进程，把对话流上传、
// 把 web 的输入注入 stdin。薄客户端：只 import model/、pkg/ 与帧契约
// （services/agentserver），不 import 服务器装配 internal/app。
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// agentVersion 是代理自身的版本（随发布流程手工推进）。
const agentVersion = "0.1.0"

// shutdownGrace 是优雅关闭给子进程的收尾预算：interrupt + 关 stdin 后等
// 当前轮跑完，到点强杀。
const shutdownGrace = 3 * time.Second

func main() {
	os.Exit(run())
}

// run 是进程主体：解析 flags → 装配 → 版本门禁 → 连接循环 → 优雅关闭。
// 返回进程退出码。票 23：--pause/--resume 是本地急停开关（不需要
// --server/--token），运行中的代理经哨兵文件即时察觉（入口门 + 1s 轮询）。
func run() int {
	var (
		flagServer      = flag.String("server", "", "Hermes 服务器地址（https://host 或 wss://host）")
		flagToken       = flag.String("token", "", "代理 Token 明文（hermes_…，purpose=agent）")
		folders         multiFlag
		flagMaxSessions = flag.Int("max-sessions", 0, "并发会话上限（默认 3）")
		flagClaudePath  = flag.String("claude-path", "", "claude 可执行文件（默认 PATH 里的 claude）")
		flagConfig      = flag.String("config", "", "可选 YAML 配置文件路径（flags 优先）")
		flagPause       = flag.Bool("pause", false, "本地急停：创建哨兵后退出，运行中的代理立即拒绝远程指令并打断会话")
		flagResume      = flag.Bool("resume", false, "解除本地急停：删除哨兵后退出")
		flagPauseFile   = flag.String("pause-file", "", "急停哨兵路径（默认 ~/.hermes-agent/paused，config 的 security.pause_file 次之）")
		// 票 24（B 层配对）：三个本机开关 + 三个可选文件路径。与 --pause
		// 同一模式：不需要 --server/--token，执行完退出（exit 0）。
		flagPair       = flag.Bool("pair", false, "生成本机配对码并打印配对串（5 分钟有效；配合运行中的代理完成网页配对）")
		flagDevices    = flag.Bool("devices", false, "列出已配对的设备")
		flagRevokeDev  = flag.String("revoke-device", "", "按设备 ID 撤销一台已配对设备（运行中的代理立即生效，无需重启）")
		flagIdentity   = flag.String("identity-file", "", "本机身份密钥路径（默认 ~/.hermes-agent/agent_identity.key）")
		flagPairedFile = flag.String("paired-devices-file", "", "已配对设备清单路径（默认 ~/.hermes-agent/paired_devices.json）")
		flagPairSess   = flag.String("pair-session-file", "", "一次性配对会话路径（默认 ~/.hermes-agent/pair_session.json）")
		// 票 66：本机 hook 开关（不需要 server/token，短路的独立分支）。
		flagHooks = flag.String("hooks", "", "本机开关：add | remove | status（管理写进 Claude Code 设置文件的转发 hook）")
		flagYes   = flag.Bool("yes", false, "--hooks add/remove 非交互确认写入")
	)
	flag.Var(&folders, "folder", "白名单目录，可重复（权威配置，spec 3 决策 6）")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// 票 66：转发 hook 与 --hooks 开关（不需要 server/token，短路分支）。
	if flag.NArg() >= 1 && flag.Arg(0) == "hook" {
		exe, _ := os.Executable()
		return runHookRelayGuarded(relayInput{Args: append([]string{"--config", *flagConfig}, flag.Args()...),
			Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv, Exe: exe})
	}
	if *flagHooks != "" {
		exe, _ := os.Executable()
		return runHooksSwitch(hooksSwitchInput{Action: *flagHooks, ConfigPath: *flagConfig, Folders: folders, Yes: *flagYes,
			Getenv: os.Getenv, Exe: exe, Interactive: stdinIsTerminal()}, os.Stdin, os.Stdout, os.Stderr)
	}

	// 急停开关（票 23）：不需要 server/token，短路的独立分支。
	if *flagPause || *flagResume {
		return runPauseSwitch(*flagPause, *flagPauseFile, *flagConfig, logger)
	}

	// 配对开关（票 24）：不需要 server/token，短路的独立分支（exit 0）。
	if *flagPair || *flagDevices || *flagRevokeDev != "" {
		return runPairingSwitch(pairingSwitchInput{
			pair:         *flagPair,
			devices:      *flagDevices,
			revoke:       *flagRevokeDev,
			identityPath: *flagIdentity,
			pairedPath:   *flagPairedFile,
			pairSessPath: *flagPairSess,
			configPath:   *flagConfig,
		}, logger)
	}

	cfg, err := loadConfig(*flagConfig, Config{
		Server:      *flagServer,
		Token:       *flagToken,
		Folders:     folders,
		MaxSessions: *flagMaxSessions,
		ClaudePath:  *flagClaudePath,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "配置错误："+err.Error())
		return 2
	}

	// 票 69 运行锁：配置加载成功后独占持有到进程退出（defer 释放；defer 的
	// LIFO 让它在 audit.Close 之后才释放——正常退出的撤除期间转发 hook 仍
	// 能看到"在运行"）。同一配置的第二个实例拿不到锁 → 退出码 1（顺带补上
	// 防重复启动）。拿锁失败（目录建不了等）同样退出：锁是转发 hook 判活
	// 的依据，没有锁的实例会让 hook 误判"没在运行"而漏转发。
	runLock, err := AcquireRunLock(*flagConfig, DefaultRunLockDir())
	if err != nil {
		if errors.Is(err, errLockBusy) {
			fmt.Fprintln(os.Stderr, "已有同配置的远程助手在运行，本次启动退出。")
		} else {
			fmt.Fprintln(os.Stderr, "运行锁获取失败："+err.Error())
		}
		return 1
	}
	defer runLock.Release()

	// 启动打印版本与白名单（票 02 验收）：排障时第一时间对得上代理与
	// CLI 的版本、代理认得的目录。
	fmt.Printf("hermes-agent %s\n", agentVersion)
	fmt.Printf("claude path: %s\n", cfg.ClaudePath)
	fmt.Printf("whitelist (%d):\n", len(cfg.Folders))
	for _, f := range cfg.Folders {
		fmt.Printf("  %s\n", f)
	}

	// 版本门禁（research 第 9 节）：低于最低版本或解析失败拒绝启动。
	versionLine, err := checkVersionGate(context.Background(), cfg.ClaudePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "版本门禁未通过："+err.Error())
		return 1
	}
	fmt.Printf("claude version: %s\n", versionLine)

	// 票 69：收件箱快路按版本门禁（≥ 2.1.234 原生 Windows；不够的 claude
	// 既不导出收件箱地址也不认识 crossSessionInbound）。不够时条目自然不会
	// 被 hook 记下，投递照旧退回 hook 通道。
	inboxAccept := versionAtLeast(versionLine, MinInboxClaudeVersion)

	// 票 66：第一次启动问一次要不要把 Hermes 的 hook 加进 Claude Code。
	exe, _ := os.Executable()
	promptHooksSetup(hooksSetupInput{ConfigPath: *flagConfig, Config: cfg, Exe: exe, Getenv: os.Getenv,
		Interactive: stdinIsTerminal()}, os.Stdin, os.Stdout, os.Stderr)

	// 本机审计（票 23）：CLI 缺省 ~/.hermes-agent/audit.jsonl；配置显式
	// 给了路径（含测试的空串语义由单测自管）以配置为准。
	auditPath := cfg.Security.AuditLog
	if auditPath == "" {
		auditPath = DefaultAuditLogPath()
	}
	audit, err := OpenAuditLog(auditPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法打开本机审计文件："+err.Error())
		return 1
	}
	defer audit.Close()

	// 急停哨兵路径：flag > YAML > 缺省（票 23）。
	pauseFile := *flagPauseFile
	if pauseFile == "" {
		pauseFile = cfg.Security.PauseFile
	}
	if pauseFile == "" {
		pauseFile = DefaultPauseFile()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 票 24：本机身份（缺文件即生成）与配对状态。身份加载失败直接退出
	// ——require_signed 默认全拦截，没有身份密钥的代理等于拒绝一切远程指令。
	identityPath := *flagIdentity
	if identityPath == "" {
		identityPath = cfg.Security.IdentityFile
	}
	if identityPath == "" {
		identityPath = DefaultIdentityFile()
	}
	identity, err := LoadOrGenerateIdentity(identityPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法加载本机身份密钥："+err.Error())
		return 1
	}
	pairedPath := *flagPairedFile
	if pairedPath == "" {
		pairedPath = DefaultPairedDevicesFile()
	}
	pairSessPath := *flagPairSess
	if pairSessPath == "" {
		pairSessPath = DefaultPairSessionFile()
	}

	// 票 69：按意愿把本配置的 hook 加回（锁已持有；此后到连接循环之间没有
	// return 1 的启动失败路径——加回之后再退出不会留下"条目在、远程助手
	// 不在"的窗口）。已经是最新就不写、不备份；失败只写一行、照常启动。
	restoreHooksOnStart(hooksLifecycleInput{ConfigPath: *flagConfig, Config: cfg, Exe: exe, Getenv: os.Getenv}, os.Stdout, os.Stderr)

	// 急停轮询（票 23）：哨兵出现即打断会话并进入拒绝态。
	manager := NewSessionManager(SessionConfig{
		Folders:     cfg.Folders,
		MaxSessions: cfg.MaxSessions,
		ClaudePath:  cfg.ClaudePath,
		Upstream:    nil, // 下面接 client
		Clock:       systemClock{},
		Log:         logger,
		Security:    cfg.Security,
		Audit:       audit,
		Identity:    identity,
		Devices:     NewDeviceStore(pairedPath),
		Pairing:     &PairSessionFile{path: pairSessPath},
		// 票 58：可选模型与推理强度清单（本机权威；升级/新增条目重启生效）。
		Models: cfg.Models,
		// 票 69：收件箱快路。InboxDir 留空用缺省 ~/.hermes-agent/inbox。
		InboxAccept: inboxAccept,
		// 票 75：空闲退场时限（sessions.idle_exit_minutes，默认 10 分钟；
		// 0 = 关闭该功能，进程保持常驻）。
		IdleExit: time.Duration(cfg.Sessions.IdleExitMinutes) * time.Minute,
	})
	manager.cfg.Security.PauseFile = pauseFile

	client := NewClient(ClientConfig{
		ServerURL:         cfg.Server,
		Token:             cfg.Token,
		Log:               logger,
		ServerFingerprint: cfg.Security.ServerFingerprint,
		OnFrame:           manager.HandleCommand,
	})
	manager.cfg.Upstream = client

	// 票 58：清单与缺省值在启动时解析一次（models 段不热加载，与 security
	// 一致）；标签取子进程实际拿到的环境与 settings（解析规则见 models.go）。
	modelsCfg := cfg.Models.Resolved()
	labelSources := loadModelLabelSources(buildClaudeEnv(os.Environ(), cfg.Security.Resolved().EnvAllow), logger)
	defaultModel, defaultEffort := modelsCfg.announceDefaults()

	// 每次认证通过：上报白名单（本地权威，服务器仅展示）+ 票 24 的指纹与
	// 门禁档位（网页据此提示配对）+ 票 58 的可选模型/推理强度清单 + 已配对
	// 设备清单 + 重报会话状态（断线期间被标 ended 的行由重连纠正）。
	announce := agentAnnouncer{client: client, folders: cfg.Folders, version: versionLine, log: logger,
		proxyFP: identity.Fingerprint(), requireSigned: cfg.Security.Resolved().RequireSigned,
		models:        modelsCfg.offeredModels(labelSources),
		efforts:       append([]string(nil), modelsCfg.efforts()...),
		defaultModel:  defaultModel,
		defaultEffort: defaultEffort,
		// 票 27：announce 带急停状态（每次发送时读哨兵，连接时与状态切换
		// 时都准确）。
		paused: func() bool { return PauseActive(pauseFile) }}
	client.cfg.OnConnected = func() {
		announce.send()
		announce.sendDevicesReport(manager)
		manager.AnnounceStates()
	}
	// 票 27：急停状态切换时立即重发 announce（web 的“已暂停”自动出现/解除）。
	// 在 WatchPause 启动前接好回调，避免与轮询协程的数据竞争。
	manager.cfg.OnPauseChange = func(bool) { announce.send() }

	// 急停轮询（票 23）：哨兵出现即打断会话并进入拒绝态；票 27 起状态切换
	// 经 OnPauseChange 立即重发 announce。
	go manager.WatchPause(ctx, time.Second)

	// 票 64：尾部同步的单 worker——session.follow 登记的条目在此串行消化
	// （出队 → 尾部同步 → 起监视器），读循环不被文件读取阻塞；ctx 取消随
	// 管理器关闭退出。
	go manager.followWorker(ctx)

	// 连接循环放后台：信号到达时取消 ctx（断开 WS），主流程等它退出。
	connDone := make(chan struct{})
	go func() {
		defer close(connDone)
		client.Run(ctx)
	}()

	fmt.Println("hermes-agent 已启动，等待服务器指令…")
	<-ctx.Done()
	fmt.Println("收到退出信号：断开连接并停止全部子进程…")
	client.Close()
	select {
	case <-connDone:
	case <-time.After(shutdownGrace):
	}
	manager.Shutdown(shutdownGrace)
	// 票 69：正常退出撤掉本配置的 hook 条目（先停子进程再撤；锁仍持有——
	// 撤除期间转发 hook 仍能看到"在运行"，最后随 run 返回释放锁）。撤不掉
	// 只写一行 stderr、退出码不变，留下的条目由转发 hook 的探测兜住。
	removeHooksOnExit(hooksLifecycleInput{ConfigPath: *flagConfig, Config: cfg, Exe: exe, Getenv: os.Getenv}, os.Stderr)
	return 0
}

// runPauseSwitch 处理 --pause / --resume（票 23）：管理急停哨兵后退出，
// 不需要 --server/--token（急停永远可达，哪怕代理没在跑）。哨兵路径
// flag > YAML 的 security.pause_file > 缺省 ~/.hermes-agent/paused。
func runPauseSwitch(pause bool, flagPauseFile, configPath string, log *slog.Logger) int {
	path := flagPauseFile
	if path == "" && configPath != "" {
		if raw, err := os.ReadFile(configPath); err == nil {
			var cfg Config
			if err := yaml.Unmarshal(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")), &cfg); err == nil && cfg.Security.PauseFile != "" {
				path = cfg.Security.PauseFile
			}
		}
	}
	if path == "" {
		path = DefaultPauseFile()
	}
	if pause {
		if err := CreatePauseFile(path); err != nil {
			fmt.Fprintln(os.Stderr, "急停失败："+err.Error())
			return 1
		}
		fmt.Printf("已进入急停：本机代理将拒绝远程指令并打断运行中的对话（哨兵 %s）\n", path)
		return 0
	}
	if err := RemovePauseFile(path); err != nil {
		fmt.Fprintln(os.Stderr, "解除急停失败："+err.Error())
		return 1
	}
	fmt.Printf("已解除急停（哨兵 %s 已删除）\n", path)
	return 0
}

// multiFlag 是可重复的 --folder。
type multiFlag []string

func (f *multiFlag) String() string { return fmt.Sprint([]string(*f)) }

func (f *multiFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

// systemClock 适配 pkg/clock（代理侧没有假时钟诉求，测试直接注入）。
type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }
func (systemClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

// agentAnnouncer 组装并发送 whitelist.announce 帧。
type agentAnnouncer struct {
	client  *Client
	folders []string
	version string
	log     *slog.Logger
	// 票 24：whitelist.announce 附带本机指纹与签名门禁档位（网页展示）。
	proxyFP       string
	requireSigned string
	// 票 27：paused 是急停哨兵读数（每次发送时取，保证与切换同步）。
	paused func() bool
	// 票 58：可选模型清单与推理强度（顺序即展示顺序），以及新对话的缺省
	// 取值（空 = 不指定）。清单不随 agent.yaml 热加载——重启代理生效。
	models        []agentserver.OfferedModel
	efforts       []string
	defaultModel  string
	defaultEffort string
}

func (a agentAnnouncer) send() {
	frame := agentserver.Frame{
		Type:          agentserver.FrameWhitelistAnnounce,
		Folders:       append([]string(nil), a.folders...),
		ClaudeVersion: a.version,
		ProxyFP:       a.proxyFP,
		RequireSigned: a.requireSigned,
		Paused:        a.paused != nil && a.paused(),
		// 票 58：清单与缺省值随每次 announce 重发（离线快照读法照常保留）。
		Models:        append([]agentserver.OfferedModel(nil), a.models...),
		Efforts:       append([]string(nil), a.efforts...),
		DefaultModel:  a.defaultModel,
		DefaultEffort: a.defaultEffort,
	}
	if err := a.client.Send(frame); err != nil {
		a.log.Warn("failed to announce whitelist", "err", err)
	}
}

// sendDevicesReport 推送已配对设备清单（票 24）：连接时上报一次，网页
// 的“设备配对与安全”区只读展示（撤销只能在本机执行）。
func (a agentAnnouncer) sendDevicesReport(m *SessionManager) {
	if m == nil || m.cfg.Devices == nil {
		return
	}
	devices, err := m.cfg.Devices.List()
	if err != nil {
		a.log.Warn("failed to read paired devices for report", "err", err)
		return
	}
	frame := agentserver.Frame{
		Type:    agentserver.FrameDevicesReport,
		Devices: viewsOf(devices),
	}
	if err := a.client.Send(frame); err != nil {
		a.log.Warn("failed to send devices report", "err", err)
	}
}

// pairingSwitchInput 是配对开关（票 24）的入参：--pair / --devices /
// --revoke-device 三选一，不需要 --server/--token。
type pairingSwitchInput struct {
	pair         bool
	devices      bool
	revoke       string
	identityPath string
	pairedPath   string
	pairSessPath string
	configPath   string
}

// runPairingSwitch 处理配对开关（票 24）：与 --pause 同一模式——本机文件
// 操作后退出，运行中的代理经文件即时感知（配对会话被消费、设备清单被
// 重读）。配置文件里显式给的路径按配置为准（与急停哨兵同一次序）。
func runPairingSwitch(in pairingSwitchInput, log *slog.Logger) int {
	identityPath := in.identityPath
	pairedPath := in.pairedPath
	pairSessPath := in.pairSessPath
	if in.configPath != "" {
		if raw, err := os.ReadFile(in.configPath); err == nil {
			var cfg Config
			if err := yaml.Unmarshal(bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF")), &cfg); err == nil {
				if identityPath == "" && cfg.Security.IdentityFile != "" {
					identityPath = cfg.Security.IdentityFile
				}
				if pairedPath == "" && cfg.Security.PairedDevicesFile != "" {
					pairedPath = cfg.Security.PairedDevicesFile
				}
				if pairSessPath == "" && cfg.Security.PairSessionFile != "" {
					pairSessPath = cfg.Security.PairSessionFile
				}
			}
		}
	}
	if identityPath == "" {
		identityPath = DefaultIdentityFile()
	}
	if pairedPath == "" {
		pairedPath = DefaultPairedDevicesFile()
	}
	if pairSessPath == "" {
		pairSessPath = DefaultPairSessionFile()
	}
	return runPairingSwitchPaths(in, pairingPaths{
		identity: identityPath, paired: pairedPath, pairSession: pairSessPath,
	}, log)
}

// pairingPaths 是解析后的三个本机文件路径（测试缝：路径解析与执行分离）。
type pairingPaths struct {
	identity    string
	paired      string
	pairSession string
}

// runPairingSwitchPaths 执行配对开关（路径已解析）：--pair 打印配对串、
// --devices 列设备、--revoke-device 撤销。
func runPairingSwitchPaths(in pairingSwitchInput, paths pairingPaths, log *slog.Logger) int {
	identity, err := LoadOrGenerateIdentity(paths.identity)
	if err != nil {
		fmt.Fprintln(os.Stderr, "无法加载本机身份密钥："+err.Error())
		return 1
	}
	devices := NewDeviceStore(paths.paired)
	switch {
	case in.pair:
		sess, err := pairSessionOrCreate(paths.pairSession, identity.Fingerprint())
		if err != nil {
			fmt.Fprintln(os.Stderr, "生成配对码失败："+err.Error())
			return 1
		}
		fmt.Print(pairingMessage(identity, sess))
		return 0
	case in.devices:
		list, err := devices.List()
		if err != nil {
			fmt.Fprintln(os.Stderr, "读取已配对设备失败："+err.Error())
			return 1
		}
		if len(list) == 0 {
			fmt.Println("还没有已配对的设备")
			return 0
		}
		for _, dev := range list {
			last := dev.LastUsedAt
			if last == "" {
				last = "从未使用"
			}
			fmt.Printf("%s\t%s\t创建于 %s\t最近使用 %s\n", dev.DeviceID, dev.Name, dev.CreatedAt, last)
		}
		return 0
	default:
		if in.revoke == "" {
			return 2
		}
		if err := devices.Remove(in.revoke); err != nil {
			fmt.Fprintln(os.Stderr, "撤销设备失败："+err.Error())
			return 1
		}
		log.Info("device revoked", "device_id", in.revoke)
		fmt.Printf("已撤销设备 %s（运行中的代理立即拒绝它，无需重启）\n", in.revoke)
		return 0
	}
}

// pairSessionOrCreate 取本次 --pair 要展示的配对会话（票 29）：已有有效会话
// （存在、未过期、未锁定/未消费）时原样复用——用户离开控制台再回来仍能看到
// 同一个码，重复运行也不会互相作废；只有缺失/过期/锁定/已消费才生成新码
// （仍保持 128-bit code 与 5 分钟 TTL，见 CreatePairSession）。
func pairSessionOrCreate(path, proxyFP string) (PairSession, error) {
	file := &PairSessionFile{path: path}
	// 只有同一本机身份下的有效会话才复用：身份密钥换过之后旧码的
	// proxy_fp 对不上，网页按新指纹算出的证明必然验不过，直接发新码。
	if sess, ok := file.active(); ok && sess.ProxyFP == proxyFP {
		return sess, nil
	}
	created, err := CreatePairSession(path, proxyFP)
	if err != nil {
		return PairSession{}, err
	}
	return *created, nil
}

// pairingMessage 拼 --pair 的控制台输出（票 29）：配对串 + 绝对到期时间 +
// “配对是一次性的、按设备一次”的说明。时间按本机时区展示，用户对照手表即可；
// 配对成功后不再需要任何配对码，后续设备管理都在本机完成。
func pairingMessage(identity *Identity, sess PairSession) string {
	expires := sess.ExpiresAt.Local().Format("2006-01-02 15:04:05")
	return fmt.Sprintf(
		"配对串（有效期至 %s，在网页“设置 → 设备配对与安全”里粘贴）:\n%s\n"+
			"本机指纹: %s（请核对网页上显示的一致）\n"+
			"配对是一次性的：每台设备只需配对一次，配对成功后不再需要任何配对码；\n"+
			"之后在本机用 hermes-agent --devices 查看设备、hermes-agent --revoke-device <id> 撤销。\n",
		expires, PairingString(identity.Fingerprint(), sess.Code), identity.FingerprintShort())
}
