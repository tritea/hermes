// hermes-agent 是远程代理的本地进程（票 02、ADR-0013/0014）：连 Hermes
// 服务器（WS 首帧认证），按白名单目录托管 claude 子进程，把对话流上传、
// 把 web 的输入注入 stdin。薄客户端：只 import model/、pkg/ 与帧契约
// （services/agentserver），不 import 服务器装配 internal/app。
package main

import (
	"bytes"
	"context"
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
	)
	flag.Var(&folders, "folder", "白名单目录，可重复（权威配置，spec 3 决策 6）")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// 急停开关（票 23）：不需要 server/token，短路的独立分支。
	if *flagPause || *flagResume {
		return runPauseSwitch(*flagPause, *flagPauseFile, *flagConfig, logger)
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
	})
	manager.cfg.Security.PauseFile = pauseFile
	go manager.WatchPause(ctx, time.Second)

	client := NewClient(ClientConfig{
		ServerURL:         cfg.Server,
		Token:             cfg.Token,
		Log:               logger,
		ServerFingerprint: cfg.Security.ServerFingerprint,
		OnFrame:           manager.HandleCommand,
	})
	manager.cfg.Upstream = client

	// 每次认证通过：上报白名单（本地权威，服务器仅展示）+ 重报会话状态
	// （断线期间被标 ended 的行由重连纠正）。
	announce := agentAnnouncer{client: client, folders: cfg.Folders, version: versionLine, log: logger}
	client.cfg.OnConnected = func() {
		announce.send()
		manager.AnnounceStates()
	}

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
}

func (a agentAnnouncer) send() {
	frame := agentserver.Frame{
		Type:          "whitelist.announce",
		Folders:       append([]string(nil), a.folders...),
		ClaudeVersion: a.version,
	}
	if err := a.client.Send(frame); err != nil {
		a.log.Warn("failed to announce whitelist", "err", err)
	}
}
