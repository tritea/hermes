// 本机安全策略的纯函数用例（票 23，BDD）：security 配置段的默认值与封闭
// 词汇校验、子进程环境净化（buildClaudeEnv）、代理侧风险分级
// （ClassifyRisk，复用 model.RequestRiskFlags 词汇）、deny 规则命中、安全
// spawn 参数（MCP 隔离/settings/--tools/--disallowedTools 与临时文件清理）、
// 证书指纹归一。全部不碰真 claude、不碰真网络（TLS 用例用 httptest）。
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"

	"runtime"
	"strings"
	"testing"
	"time"

	"path/filepath"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// TestSecurityDefaults 零值 security 段按票 23/28 落默认：mode=standard、
// always_ask 为高风险写法清单（不再是整类四件套）、red=ask、
// when_local_active=deny、max_messages_per_hour=60。
// Resolved 返回副本：原配置不被改写（不可变约定）。
func TestSecurityDefaults(t *testing.T) {
	original := SecurityConfig{}
	got := original.Resolved()
	assert.Equal(t, SecurityModeStandard, got.Mode)
	assert.Equal(t, DefaultAlwaysAsk, got.AlwaysAsk)
	assert.Equal(t, SecurityRedAsk, got.Red)
	assert.Equal(t, SecurityLocalDeny, got.WhenLocalActive)
	assert.Equal(t, DefaultMaxMessagesPerHour, got.MaxMessagesPerHour)
	assert.Equal(t, SecuritySignAll, got.RequireSigned, "票 24：签名门禁默认 all（安全默认）")
	assert.Equal(t, DefaultEnvAllow, got.EnvAllow, "env_allow 为空时取已核实的 OS+Claude 基线（research §12.3）")
	// 不可变：原零值不被污染
	assert.Empty(t, original.Mode)
	assert.Empty(t, original.AlwaysAsk)

	// 显式值不被默认覆盖；负数限额表示关闭（测试用）
	explicit := SecurityConfig{
		Mode:               SecurityModeStrict,
		Red:                SecurityRedDeny,
		WhenLocalActive:    SecurityLocalAllow,
		MaxMessagesPerHour: -1,
	}.Resolved()
	assert.Equal(t, SecurityModeStrict, explicit.Mode)
	assert.Equal(t, SecurityRedDeny, explicit.Red)
	assert.Equal(t, SecurityLocalAllow, explicit.WhenLocalActive)
	assert.Equal(t, -1, explicit.MaxMessagesPerHour)
	assert.Equal(t, DefaultAlwaysAsk, explicit.AlwaysAsk, "未显式给出时补默认清单")
}

// TestSecurityStrictForcesRedDeny strict 档强制红=禁止（即使用户写 red: ask）。
func TestSecurityStrictForcesRedDeny(t *testing.T) {
	got := SecurityConfig{Mode: SecurityModeStrict, Red: SecurityRedAsk}.Resolved()
	assert.Equal(t, SecurityRedDeny, got.Red, "strict 档红色一律禁止（票 23）")
}

// TestLoadConfigSecurityValidation 封闭词汇校验（票 23）：mode/red/
// when_local_active 出词汇即报错；security.max_sessions 在顶层未显式
// 覆盖时生效。
func TestLoadConfigSecurityValidation(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
		return path
	}
	base := "server: https://hermes.example.com\ntoken: hermes_x\nfolders: [C:/work]\n"

	for name, body := range map[string]string{
		"bad-mode.yaml":  base + "security:\n  mode: yolo\n",
		"bad-red.yaml":   base + "security:\n  red: maybe\n",
		"bad-local.yaml": base + "security:\n  when_local_active: sometimes\n",
	} {
		_, err := loadConfig(write(name, body), Config{})
		require.Error(t, err, "%s 应校验失败", name)
	}

	// security.max_sessions 生效（顶层未覆盖）；flag 覆盖优先于它。
	cfg, err := loadConfig(write("sec-max.yaml", base+"security:\n  max_sessions: 7\n"), Config{})
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.MaxSessions)
	cfg, err = loadConfig(write("sec-max.yaml", base+"security:\n  max_sessions: 7\n"), Config{MaxSessions: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, cfg.MaxSessions, "flag 显式覆盖优先于 security.max_sessions")

	// 恶意密钥类变量即便出现在配置里也进不了子进程：白名单机制在
	// buildClaudeEnv，这里只锁配置面。
	cfg, err = loadConfig(write("ok.yaml", base+"security:\n  mode: observe\n  red: deny\n"), Config{})
	require.NoError(t, err)
	assert.Equal(t, SecurityModeObserve, cfg.Security.Mode)
	assert.Equal(t, SecurityRedDeny, cfg.Security.Red)
}

// TestBuildClaudeEnv 环境净化（票 23，research §12.3）：只放行 allow 清单
// （Windows 大小写不敏感），密钥类变量绝不出现；代理固定注入
// DISABLE_AUTOUPDATER 与 CLAUDE_CODE_SUBPROCESS_ENV_SCRUB。
func TestBuildClaudeEnv(t *testing.T) {
	host := []string{
		"PATH=/usr/bin",
		"TEMP=C:\\Temp",
		"AWS_SECRET_ACCESS_KEY=leak-me",
		"GITHUB_TOKEN=leak-me",
		"DATABASE_URL=postgres://leak",
		"HERMES_TOKEN=leak-me",
		"CUSTOM_SECRET=leak-me",
		"FAKE_CLAUDE_PERMISSIONS=1",
	}
	allow := append(append([]string{}, DefaultEnvAllow...), "FAKE_CLAUDE_*")

	env := buildClaudeEnv(host, allow)
	joined := strings.Join(env, "\n")
	assert.Contains(t, env, "PATH=/usr/bin")
	assert.Contains(t, env, "DISABLE_AUTOUPDATER=1")
	assert.Contains(t, env, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1")
	assert.Contains(t, env, "HERMES_AGENT_SESSION=1", "票 66：远程助手自己的进程带环境标记")
	assert.Contains(t, env, "FAKE_CLAUDE_PERMISSIONS=1", "前缀规则放行 FAKE_CLAUDE_*")
	for _, secret := range []string{"AWS_SECRET_ACCESS_KEY", "GITHUB_TOKEN", "DATABASE_URL", "HERMES_TOKEN", "CUSTOM_SECRET"} {
		assert.NotContains(t, joined, secret+"=", "密钥类变量 %s 不可见", secret)
	}

	// Windows 大小写不敏感：小写 allow 条目命中大写宿主变量。
	if runtime.GOOS == "windows" {
		assert.Contains(t, buildClaudeEnv([]string{"PATH=/usr/bin"}, []string{"path"}), "PATH=/usr/bin")
	} else {
		assert.NotContains(t, buildClaudeEnv([]string{"PATH=/usr/bin"}, []string{"path"}), "PATH=/usr/bin")
	}

	// allow 之外一律不继承：未知变量直接被滤掉。
	strict := buildClaudeEnv([]string{"MY_TOOLBOX_FLAG=1"}, DefaultEnvAllow)
	assert.NotContains(t, strings.Join(strict, "\n"), "MY_TOOLBOX_FLAG")

	// 空宿主环境也有三条固定注入。
	bare := buildClaudeEnv(nil, DefaultEnvAllow)
	assert.Contains(t, bare, "DISABLE_AUTOUPDATER=1")
	assert.Contains(t, bare, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1")
	assert.Contains(t, bare, "HERMES_AGENT_SESSION=1")
}

// TestClassifyRisk 代理侧风险分级（票 23）：单一事实源是
// model.RequestRiskFlags；出界路径与未允许 MCP 由代理自己判红——不依赖
// 服务器给的任何标记。相对路径按“会话 cwd 在白名单内”的等价判定收口。
func TestClassifyRisk(t *testing.T) {
	root := t.TempDir()
	whitelist := []string{root}
	sub := filepath.Join(root, "sub")

	cases := []struct {
		name       string
		tool       string
		input      string
		whitelist  []string
		mcp        []string
		wantRisk   string
		wantReason []string
	}{
		{
			name: "只读内置工具=绿", tool: "Read", input: `{"file_path":"x.go"}`,
			wantRisk: RiskGreen,
		},
		{
			name: "Grep/Glob/WebSearch/LSP 都是绿", tool: "Grep", input: `{"pattern":"x"}`,
			wantRisk: RiskGreen,
		},
		{
			name: "白名单内编辑=黄", tool: "Edit", input: `{"file_path":"` + sub + `/a.go"}`,
			wantRisk: RiskYellow,
		},
		{
			name: "Bash 普通命令=黄", tool: "Bash", input: `{"command":"go test ./..."}`,
			wantRisk: RiskYellow,
		},
		{
			name: "Bash 风险命令=红（复用 RiskFlags）", tool: "Bash", input: `{"command":"git push --force origin"}`,
			wantRisk: RiskRed, wantReason: []string{"force_push"},
		},
		{
			name: "白名单外路径=红", tool: "Write", input: `{"file_path":"C:/elsewhere/evil.txt"}`,
			whitelist: []string{root}, wantRisk: RiskRed, wantReason: []string{"out_of_whitelist"},
		},
		{
			name: "相对路径出界（.. 逃逸）=红", tool: "Edit",
			input:     `{"file_path":"sub/../../escape.txt"}`,
			whitelist: []string{root}, wantRisk: RiskRed, wantReason: []string{"out_of_whitelist"},
		},
		{
			name: "相对路径留在白名单内=黄", tool: "Edit", input: `{"file_path":"sub/rel.txt"}`,
			whitelist: []string{root}, wantRisk: RiskYellow,
		},
		{
			name: "未允许 MCP=红", tool: "mcp__devices__reboot", input: `{}`,
			wantRisk: RiskRed, wantReason: []string{"disallowed_mcp"},
		},
		{
			name: "允许清单内的 MCP=黄", tool: "mcp__docs__search", input: `{"q":"x"}`,
			mcp:      []string{"docs"},
			wantRisk: RiskYellow,
		},
		{
			name: "sudo 命令=红", tool: "Bash", input: `{"command":"sudo rm x"}`,
			wantRisk: RiskRed, wantReason: []string{"use_sudo"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			risk, reasons := ClassifyRisk(tc.tool, json.RawMessage(tc.input), tc.whitelist, tc.mcp)
			assert.Equal(t, tc.wantRisk, risk)
			assert.Equal(t, tc.wantReason, reasons)
		})
	}

	// 空输入不炸：畸形 JSON 原样分级（Bash → 黄）。
	risk, _ := ClassifyRisk("Bash", json.RawMessage("not-json"), whitelist, nil)
	assert.Equal(t, RiskYellow, risk)
}

// TestDenyHit deny 规则命中（票 23）：裸工具名全量拒绝；Bash(模式) 只命中
// 命令子串；Tool(名字) 剥壳等价裸名。
func TestDenyHit(t *testing.T) {
	cases := []struct {
		rule   string
		tool   string
		input  string
		wanted bool
	}{
		{"Bash", "Bash", `{"command":"ls"}`, true},
		{"bash", "Bash", `{"command":"ls"}`, true},
		{"Bash", "Edit", `{"file_path":"x"}`, false},
		{"WebFetch", "WebFetch", `{"url":"https://x"}`, true},
		{"Tool(Bash)", "Bash", `{"command":"ls"}`, true},
		{"Bash(git push)", "Bash", `{"command":"git push origin main"}`, true},
		{"Bash(git push)", "Bash", `{"command":"git status"}`, false},
		{"Bash(git push)", "Edit", `{"file_path":"x"}`, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.wanted, denyHit(tc.rule, tc.tool, json.RawMessage(tc.input)),
			"rule=%s tool=%s", tc.rule, tc.tool)
	}
}

// TestBuildSecuritySpawn 安全 spawn 参数（票 23，research §12）：默认配置
// 做 MCP 隔离（--strict-mcp-config + 空 mcp-config 临时文件）与 always_ask
// （--settings 临时文件，deny > ask > allow 的求值序把 ask 顶过本机 allow）；
// observe 只留只读工具；deny 裸名走 --disallowedTools。cleanup 删临时目录。
func TestBuildSecuritySpawn(t *testing.T) {
	t.Run("默认配置：MCP 隔离 + settings ask", func(t *testing.T) {
		spawn, err := buildSecuritySpawn(SecurityConfig{}.Resolved(), false)
		require.NoError(t, err)
		require.NotNil(t, spawn)
		defer spawn.cleanup()
		assert.Contains(t, spawn.args, "--strict-mcp-config")
		assert.Contains(t, spawn.args, "--mcp-config")
		assert.Contains(t, spawn.args, "--settings")
		assert.NotContains(t, spawn.args, "--tools")
		assert.NotContains(t, spawn.args, "--disallowedTools")

		mcpPath := spawn.args[indexOf(spawn.args, "--mcp-config")+1]
		raw, err := os.ReadFile(mcpPath)
		require.NoError(t, err)
		assert.JSONEq(t, `{"mcpServers":{}}`, string(raw), "空 MCP 清单=不加载任何 MCP")

		settingsPath := spawn.args[indexOf(spawn.args, "--settings")+1]
		raw, err = os.ReadFile(settingsPath)
		require.NoError(t, err)
		var settings map[string]any
		require.NoError(t, json.Unmarshal(raw, &settings))
		assert.Equal(t, true, settings["disableClaudeAiConnectors"])
		perms, _ := settings["permissions"].(map[string]any)
		// 票 28：默认 ask 是高风险写法清单（不再是整类四件套）；清单本身
		// 由 TestDefaultAlwaysAskPinsHighRiskPatterns 逐项钉住。
		assert.Equal(t, stringSliceToAny(DefaultAlwaysAsk), perms["ask"])

		// 临时文件都在同一个一次性目录里，cleanup 后不可读。
		spawn.cleanup()
		_, err = os.ReadFile(mcpPath)
		require.Error(t, err, "cleanup 应删除临时目录")
	})

	t.Run("observe 模式收窄到只读工具", func(t *testing.T) {
		spawn, err := buildSecuritySpawn(SecurityConfig{Mode: SecurityModeObserve}.Resolved(), false)
		require.NoError(t, err)
		defer spawn.cleanup()
		idx := indexOf(spawn.args, "--tools")
		require.GreaterOrEqual(t, idx, 0)
		assert.Equal(t, "Read,Grep,Glob", spawn.args[idx+1])
	})

	t.Run("deny 裸名进 disallowedTools，模式规则不进", func(t *testing.T) {
		spawn, err := buildSecuritySpawn(SecurityConfig{
			Deny: []string{"Bash", "Bash(git push)", "Tool(WebFetch)"},
		}.Resolved(), false)
		require.NoError(t, err)
		defer spawn.cleanup()
		idx := indexOf(spawn.args, "--disallowedTools")
		require.GreaterOrEqual(t, idx, 0)
		assert.Equal(t, "Bash,WebFetch", spawn.args[idx+1], "只有裸工具名能从工具面移除；命令模式留在 settings deny")
	})

	t.Run("MCP 显式清单不隔离", func(t *testing.T) {
		spawn, err := buildSecuritySpawn(SecurityConfig{MCP: []string{"docs"}}.Resolved(), false)
		require.NoError(t, err)
		defer spawn.cleanup()
		assert.NotContains(t, spawn.args, "--strict-mcp-config")
	})
}

// TestDefaultAlwaysAskPinsHighRiskPatterns 钉住票 28 的默认高风险清单：
// 普通命令/文件修改不再整类询问；清单只含经真 claude 2.1.91 实测能强制
// 命中的写法（首/尾 `*` 与 `**`，见 security.go 注释与 deploy.md §5）。
func TestDefaultAlwaysAskPinsHighRiskPatterns(t *testing.T) {
	assert.Equal(t, []string{
		"Bash(rm -rf *)", "Bash(rm -fr *)", "Bash(rm -r -f *)", "Bash(rm -f -r *)",
		"Bash(*--force*)", "Bash(*-f origin*)",
		"Bash(*--no-verify*)",
		"Bash(sudo *)", "Bash(* sudo *)",
		"Edit(**/.env)", "Write(**/.env)",
		"Edit(**/.ssh/**)", "Write(**/.ssh/**)",
		"Edit(**/.gnupg/**)", "Write(**/.gnupg/**)",
		"Edit(**/.claude/settings.json)", "Write(**/.claude/settings.json)",
	}, DefaultAlwaysAsk)

	joined := strings.Join(DefaultAlwaysAsk, "\n")
	for _, want := range []string{"rm -rf", "--force", "--no-verify", "sudo", ".env", ".ssh", ".gnupg", ".claude/settings.json"} {
		assert.Contains(t, joined, want, "清单应对齐 model.RequestRiskFlags 的高风险写法")
	}
	// 实测：含管道的规则不会命中含管道的命令（本机 allow Bash 时直接放行，
	// 不弹审批）——这类规则不得进入默认清单，避免给人“已强制审批”的错觉。
	for _, rule := range DefaultAlwaysAsk {
		assert.NotContains(t, rule, "|", "含管道的规则无法强制审批（票 28 实测）")
	}
	// 整类兜底仍可用：显式写 [Bash] 回到每次命令都问。
	explicit := SecurityConfig{AlwaysAsk: []string{"Bash"}}.Resolved()
	assert.Equal(t, []string{"Bash"}, explicit.AlwaysAsk, "用户显式整类配置不被默认清单覆盖")
}

// stringSliceToAny 把 []string 折成 JSON 解码后的 []any（settings 断言用）。
func stringSliceToAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// TestNormalizeFingerprint 指纹归一（票 23）：冒号/空格/大小写都不影响比对。
func TestNormalizeFingerprint(t *testing.T) {
	fp := strings.Repeat("ab", 32)
	assert.Equal(t, fp, normalizeFingerprint(strings.ToUpper(fp)))
	assert.Equal(t, fp, normalizeFingerprint(strings.ToUpper(joinColons(fp))))
	assert.Equal(t, fp, normalizeFingerprint("  "+joinColons(fp)+"\n"))
	assert.Equal(t, "zz", normalizeFingerprint("zz"), "非指纹字符不猜语义：原样小写保留（比对时必然不等）")
}

// TestValidateServerTransport 明文通道门禁（票 23）：非 loopback 拒 ws://；
// loopback 允许（本地开发）；wss 恒放行。
func TestValidateServerTransport(t *testing.T) {
	for _, url := range []string{
		"ws://hermes.example.com/api/v1/agent/ws",
		"ws://192.0.2.10:8080/api/v1/agent/ws",
		"wss://hermes.example.com/api/v1/agent/ws",
		"wss://127.0.0.1:8080/api/v1/agent/ws",
		"ws://localhost:8080/api/v1/agent/ws",
		"ws://127.0.0.1:8080/api/v1/agent/ws",
		"ws://[::1]:8080/api/v1/agent/ws",
	} {
		err := validateServerTransport(url)
		shouldPass := strings.Contains(url, "localhost") || strings.Contains(url, "127.0.0.1") ||
			strings.Contains(url, "[::1]") || strings.HasPrefix(url, "wss://")
		if shouldPass {
			assert.NoError(t, err, "%s 应放行", url)
		} else {
			assert.Error(t, err, "%s 应拒绝（明文通道到非 loopback）", url)
		}
	}
}

// tlsServerFingerprint 取 httptest TLS 服务证书的 SHA-256 hex（与代理侧
// 同一算法）。
func tlsServerFingerprint(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	return sha256Hex(srv.Certificate().Raw)
}

// tlsFakeServer 起一个 TLS 假代理通道端点（认证回 auth_ok）。
func tlsFakeServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		var f agentserver.Frame
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := wsjson.Read(ctx, ws, &f); err != nil || f.Type != agentserver.FrameAuth {
			_ = wsjson.Write(ctx, ws, agentserver.Frame{Type: agentserver.FrameAuthError})
			return
		}
		_ = wsjson.Write(ctx, ws, agentserver.Frame{Type: agentserver.FrameAuthOK, AgentID: "tls-agent"})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestDialFingerprint 证书指纹钉扎（票 23）：指纹匹配才握手成功；不匹配
// 在 WS 升级之前被拒。
func TestDialFingerprint(t *testing.T) {
	srv := tlsFakeServer(t)

	t.Run("指纹匹配：握手成功", func(t *testing.T) {
		c := NewClient(ClientConfig{
			ServerURL:         srv.URL,
			Token:             "hermes_x",
			Log:               testLogger(t),
			ServerFingerprint: tlsServerFingerprint(t, srv),
			PingInterval:      -1,
		})
		conn, err := c.dial(context.Background())
		require.NoError(t, err)
		_ = conn.CloseNow()
	})

	t.Run("指纹不匹配：拨号被拒", func(t *testing.T) {
		wrong := strings.Repeat("ff", 32)
		c := NewClient(ClientConfig{
			ServerURL:         srv.URL,
			Token:             "hermes_x",
			Log:               testLogger(t),
			ServerFingerprint: wrong,
			PingInterval:      -1,
		})
		_, err := c.dial(context.Background())
		require.Error(t, err, "指纹不匹配必须在升级前拒绝")
	})

	t.Run("非 loopback 明文 ws 拨号被拒", func(t *testing.T) {
		c := NewClient(ClientConfig{ServerURL: "ws://hermes.example.com", Token: "hermes_x", Log: testLogger(t)})
		_, err := c.dial(context.Background())
		require.Error(t, err)
	})
}

// TestSpawnEnvScrub_Subprocess 真子进程断言（票 23）：经会话管理器 spawn 的
// 假 claude 收到的环境里，密钥类变量不可见、白名单变量与两条固定注入可见。
// 转储开关本身也在白名单里（显式条目），否则净化会把断言通道一起剥掉。
func TestSpawnEnvScrub_Subprocess(t *testing.T) {
	dump := filepath.Join(t.TempDir(), "child-env.txt")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "leak-me")
	t.Setenv("GITHUB_TOKEN", "leak-me")
	t.Setenv("DATABASE_URL", "postgres://leak")
	t.Setenv("FAKE_CLAUDE_DUMP_ENV_FILE", dump)

	allow := append(append([]string{}, DefaultEnvAllow...), "FAKE_CLAUDE_DUMP_ENV_FILE")
	m, _ := newTestManager(t, func(c *SessionConfig) {
		c.Security.EnvAllow = allow
	})
	m.HandleCommand(agentserver.Frame{
		Type: agentserver.FrameSessionStart, SessionRowID: "row-scrub", ClaudeSessionID: "sid-scrub",
		Cwd: startOf(m), Text: "你好",
	})
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(dump)
		return err == nil && strings.Contains(string(raw), "PATH=")
	}, 5*time.Second, 20*time.Millisecond, "假 claude 应在启动时转储环境")

	raw, err := os.ReadFile(dump)
	require.NoError(t, err)
	child := string(raw)
	assert.Contains(t, child, "FAKE_CLAUDE_DUMP_ENV_FILE=")
	assert.Contains(t, child, "DISABLE_AUTOUPDATER=1")
	assert.Contains(t, child, "CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1")
	assert.NotContains(t, child, "AWS_SECRET_ACCESS_KEY=leak-me", "父进程环境里的密钥不在子进程环境里")
	assert.NotContains(t, child, "GITHUB_TOKEN=leak-me")
	assert.NotContains(t, child, "DATABASE_URL=postgres://leak")
}

// indexOf 取切片里首个匹配下标（缺失 -1）。测试辅助。
func indexOf(slice []string, want string) int {
	for i, s := range slice {
		if s == want {
			return i
		}
	}
	return -1
}

// joinColons 把 hex 串两两一组加冒号（指纹展示形态）。测试辅助。
func joinColons(hexStr string) string {
	parts := make([]string, 0, len(hexStr)/2)
	for i := 0; i+1 < len(hexStr); i += 2 {
		parts = append(parts, hexStr[i:i+2])
	}
	return strings.Join(parts, ":")
}

// TestBuildSecuritySpawn_InboxSettingsKey 票 69：inboxAccept 真 → 这份只对
// 该进程生效的 --settings 含 crossSessionInbound=accept，且 MCP 显式清单
// （本来不生成设置文件）时也生成；假 → 不含该键、MCP 显式清单时仍不生成。
func TestBuildSecuritySpawn_InboxSettingsKey(t *testing.T) {
	t.Run("真：默认配置并入 accept", func(t *testing.T) {
		spawn, err := buildSecuritySpawn(SecurityConfig{}.Resolved(), true)
		require.NoError(t, err)
		require.NotNil(t, spawn)
		defer spawn.cleanup()
		idx := indexOf(spawn.args, "--settings")
		require.GreaterOrEqual(t, idx, 0)
		raw, err := os.ReadFile(spawn.args[idx+1])
		require.NoError(t, err)
		var settings map[string]any
		require.NoError(t, json.Unmarshal(raw, &settings))
		assert.Equal(t, "accept", settings["crossSessionInbound"])
		assert.Equal(t, true, settings["disableClaudeAiConnectors"])
	})

	t.Run("真：MCP 显式清单也生成设置文件", func(t *testing.T) {
		spawn, err := buildSecuritySpawn(SecurityConfig{MCP: []string{"docs"}}.Resolved(), true)
		require.NoError(t, err)
		require.NotNil(t, spawn)
		defer spawn.cleanup()
		assert.NotContains(t, spawn.args, "--strict-mcp-config", "显式清单不隔离")
		idx := indexOf(spawn.args, "--settings")
		require.GreaterOrEqual(t, idx, 0, "只为并 accept 键也生成设置文件")
		raw, err := os.ReadFile(spawn.args[idx+1])
		require.NoError(t, err)
		var settings map[string]any
		require.NoError(t, json.Unmarshal(raw, &settings))
		assert.Equal(t, "accept", settings["crossSessionInbound"])
	})

	t.Run("假：不含该键", func(t *testing.T) {
		spawn, err := buildSecuritySpawn(SecurityConfig{}.Resolved(), false)
		require.NoError(t, err)
		defer spawn.cleanup()
		idx := indexOf(spawn.args, "--settings")
		require.GreaterOrEqual(t, idx, 0)
		raw, err := os.ReadFile(spawn.args[idx+1])
		require.NoError(t, err)
		var settings map[string]any
		require.NoError(t, json.Unmarshal(raw, &settings))
		_, has := settings["crossSessionInbound"]
		assert.False(t, has, "版本不够不加键")
	})
}
