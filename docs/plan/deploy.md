# Hermes 部署参考

> 读者：部署与运维。本文只写“上线时会踩”的东西：反代超时、密钥清单、升级顺序与文档界面的暴露面。配置项的完整清单见 `system-design.md` 第 5 节，默认值与上限见第 6 节。

## 1. 反向代理（Traefik）

- **读超时必须大于最长挂起。** PermissionRequest 的 hook 调用会在服务端挂到 `hooks.wait_seconds`（默认 300，最大 540 秒）才回包，长轮询 `GET /events` 挂最多 25 秒。Traefik 的 `transport.respondingTimeouts.readTimeout` 要取 **wait_seconds + 30 秒余量**（部署默认下 ≥ 330s），否则挂起中的调用被代理掐断，Claude Code 收到的是代理错误而不是 Hermes 的空回应。
- 服务自身不设 `ReadTimeout/WriteTimeout`（tech-patterns 4.2）：同一个原因，超时交给代理层。
- **不要在前面放 CDN。** 每个客户端地址都会进审计与登录提醒；CDN 会把所有来源换成节点地址，找回密码与注册的每地址限流（每小时 5 次）也会被整个 CDN 网段共享。另外 hook 挂起是长连接，CDN 的边缘超时普遍小于 60 秒。
- `server.trusted_proxies` 填 Traefik 的网段：只有可信代理的转发头里的地址才被采用（system-design 第 4 节“客户端地址”）。留空则所有请求按直连对端记地址——在 Traefik 之后部署时这会把地址记错。

## 2. 密钥清单（全部必填的先核对再启动）

| 密钥 | 要求 | 泄漏后果与轮换 |
|---|---|---|
| `auth.jwt_secret` | ≥ 32 字节随机 | 能伪造任意用户的 Access Token；轮换后所有登录需要重新登录 |
| `crypto.master_keys` + `crypto.active_key` | 每把 ≥ 32 字节 base64，激活编号指向其中一把 | 能解密全部请求正文与提醒正文；轮换是**加新钥并切换激活**（旧数据读时解密），旧钥删除前必须先重加密（`hermes reencrypt`） |
| `mail.smtp.*` | SMTP 账号与口令 | 只能借域名发信；换口令即轮换 |
| `webpush.vapid_*` | 可选；公钥 + 私钥成对，用 `hermes vapid gen` 生成 | 私钥泄漏可给该域名发推送；换一对后浏览器订阅要重新登记 |

启动即校验：缺密钥、长度不足、`public_url` 不是 HTTPS 绝对地址都会退出（system-design 第 5 节）。不要把密钥放进环境变量文件后提交；轮换过的密钥按泄漏处理。

## 3. 升级顺序（migrate 先于回滚面）

1. 备份 SQLite 文件（或 PostgreSQL 快照）——升级前的最后一个动作。
2. `hermes migrate` 先跑：服务启动时会检查迁移状态，有未执行的迁移直接报错退出（system-design 3.8），所以**新版本二进制 + 先迁移**是唯一正确顺序；迁移只向前（ADR-0003），回滚二进制不回滚库。
3. 换二进制，`GET /readyz` 返回 200 才接流量。
4. 服务重启会把遗留的 `pending` 请求标为 `abandoned`（对端回空回应）：滚动重启挑没有挂起调用的窗口，或接受那几秒内的确认走本地弹窗。
5. 票 68（统一对话）没有数据库迁移，也不改写存量数据：升级时重建并部署服务端与前端即可，远程助手不用更新；回退时把前端与服务端二进制换回旧版即可。新版本启动后会给没有跟随行的本机对话补建只读跟随行（`view_only`，旧前端不显示，旧服务端照常清理），那不是迁移的一部分。
6. 票 73（统一输入）同样没有数据库迁移、不改存量数据、不改任何代理帧：升级时重建并部署服务端与前端即可，远程助手不用重建；旧接口 `POST /agent/sessions/interject` 与 `POST /sessions/{id}/messages` 原样保留，旧前端与旧客户端照常工作。回退时把服务端与前端一起换回旧版：旧版本不认识 `say`，回退前已建的指令与消息都是既有表里的正常行，旧版本照常显示与送达。
7. 票 78（验证弹窗「N 天内不再要求」）没有数据库迁移：复用现有 `login_sessions.step_up_verified_until` 列，只是写入更远的到期时间。升级时重建并部署服务端与前端即可；旧前端不带 `remember_days` 照常工作（服务端按缺省 30 分钟处理），旧服务端忽略新前端带的 `remember_days`（未知键不报错），滚动升级无窗口期。回退时把服务端与前端换回旧版即可，已写入的更长解锁态旧版本原样读到（守卫续期会把超出的部分在下次操作时缩回 30 分钟，符合旧语义）。

## 4. 暴露面

- `/swagger/*any` 默认不挂载（`server.docs_enabled`，默认 false）。公开部署保持关闭；要看文档用 `api.md` 或在管理网段临时开启。
- `/healthz`、`/readyz` 无需认证，内容只有状态——可以放行监控探针，不必隐藏。
- 其余接口全部要求 Bearer 凭证；API Token（`hermes_` 前缀）只能上报 hook 接收接口，Access Token 不能。

## 5. 远程代理安全配置（票 23）

远程代理（hermes-agent）是"被网页驱动、能在这台电脑上执行命令"的进程，安全目标：**即使服务器与网页登录同时被盗，这台电脑也不能被用来做超出本机策略的事**。以下配置全部在**代理所在电脑的本机文件**里（flags 或 YAML），网页与服务器都改不了（完整速查版在仓库根 `DEPLOY.md` §7，那份不进 git——以本节为准提交）。

### security 配置段（代理 YAML）

```yaml
security:
  mode: standard          # off=拒绝一切远程指令 | observe=只读 | standard | strict(红色一律禁止)
  always_ask: []          # 空=内置高风险写法清单；也可显式写整类（如 [Bash]）
  deny: []                # 工具名或 Bash(命令模式)，直接拒绝不询问
  red: ask                # ask=红色走审批 | deny=红色一律禁止（strict 强制 deny）
  server_fingerprint: ""  # 服务器证书 SHA-256（冒号/大小写不敏感）；非空则钉扎校验
  env_allow: []           # 子进程环境白名单；空=内置安全基线（OS + Claude 运行/认证必需项）
  mcp: []                 # 远程会话可用的 MCP 服务器；空=远程会话不加载任何 MCP
  max_sessions: 3         # 并发会话上限（顶层 max_sessions 未写时生效）
  max_messages_per_hour: 60 # 远程指令滑动窗口限额；负数关闭
  when_local_active: deny # 本机 Claude 仍有活动时拒绝接管（deny=守卫开，allow=关）
  transcript_watch_interval: 5s # 票 64：跟随的轮询间隔（名下每条对话每 5 秒一次 stat）；0/负数关闭
  transcript_watch_probation: 15s # 票 40：外部行判定的观察期，只在网页这边的进程存活期间及其退出宽限内生效；0/负数=不设观察期（未知行当场判外部）
  require_signed: all     # 票 24 签名门禁：all（默认，全拦截）| write_and_approve | red_only | off
  audit_log: ""           # 本机审计 JSONL 路径；空=默认 ~/.hermes-agent/audit.jsonl
  pause_file: ""          # 急停哨兵路径；空=默认 ~/.hermes-agent/paused
  # 票 24 的本机文件（默认都放在 ~/.hermes-agent/）：
  identity_file: ""       # 本机身份密钥（0600，缺文件自动生成）
  paired_devices_file: "" # 已配对设备清单（0600）
  pair_session_file: ""   # 一次性配对会话（0600）
```

### 默认审批范围与两种用法（票 28）

`always_ask` 决定哪些工具调用**即使本机 Claude Code 的允许规则放行也必须审批**。票 28 起默认值不再是整类 `Bash/Edit/Write/WebFetch`（那样每条命令、每次改文件都要在手机上点一次），而是与 `model.RequestRiskFlags` 对齐的**高风险写法清单**：

- 递归删除：`Bash(rm -rf *)`、`Bash(rm -fr *)`、`Bash(rm -r -f *)`、`Bash(rm -f -r *)`
- 强制推送：`Bash(*--force*)`、`Bash(*-f origin*)`
- 跳过 hooks 的提交：`Bash(*--no-verify*)`
- 提权：`Bash(sudo *)`、`Bash(* sudo *)`
- 敏感路径写入：`Edit/Write(**/.env)`、`Edit/Write(**/.ssh/**)`、`Edit/Write(**/.gnupg/**)`、`Edit/Write(**/.claude/settings.json)`

两种配置用法：

```yaml
security:
  # 用法一（默认）：只在命中上面的高风险写法时审批；普通命令/文件修改沿用
  # 电脑上 Claude Code 原有的允许规则。
  always_ask: []
  # 用法二：显式写整类，回到“每次使用都问”（票 23 的旧行为）。
  always_ask: [Bash, Edit, Write, WebFetch]
```

清单为空时注入内置高风险清单；显式给出时以用户清单为准（不会合并）。

**规则写法实测结论（claude 2.1.91，2026-12-13，临时目录 + `--no-session-persistence`）**：

- 精确串规则可以强制弹 `can_use_tool`；`*` 只在规则**首/尾**有效——前缀（`Bash(echo X*)`）、后缀（`Bash(* X)`）、首尾同时出现的子串匹配（`Bash(*--force*)`）都实测能强制审批。
- **中段 `*` 不生效**（`Bash(echo * X)` 对 `echo A X` 不弹），所以默认清单不使用中段通配。
- 含 `|` 的规则不会命中含管道的命令（本机 allow Bash 时 `echo X | bash` 直接执行、代理根本收不到审批请求）。因此“把下载内容直接交给 shell”**无法用 ask 规则强制**；它仍由代理侧风险分级标红，但只有在这次调用因其他原因进入审批时才可见。需要更强保证时，请不要在本机给 Bash 开整类允许规则，或在 `deny` 里显式拒绝相关命令。
- 文件工具的 `**` 跨目录 glob 实测有效：`Edit(**/.env)` 命中任意层级的绝对路径 `.env`。

### “本对话内不再询问”（票 28）

审批卡（网页对话内与收件箱详情）在远程助手会话的权限请求上提供“本对话内不再询问”。点一次后：

- 本机签名验证仍然先跑（`require_signed` 要求时，验签失败不记忆、不执行）；
- 代理在**本次会话进程**内记住该工具；之后同工具的**黄色/绿色**调用直接放行（不转发服务器，审计 `permission.auto_allowed`，原因 `remembered`）；
- **红色调用仍然转发审批**；deny 规则、observe 只读、strict 或 `red: deny` 照常先否决；
- 对话结束（进程退出）或代理重启后记忆清空，需要重新审批。集合只在内存，不落盘。

### 接管后的跟随与单写者（票 33/64）

电脑上的窗口对一条**接管**过的会话继续写什么，网页就跟到什么：远程助手登记这台电脑名下的每条对话（来源两处——远程会话的 spawn，与代理连上服务器后按行下发的 `session.follow`），监视器从登记起一直轮询（`security.transcript_watch_interval`，默认 5s、0/负数关闭），**进程退出不再是停止点**。发现不属于远程子进程的外部追加时，把新行按历史回填的同一套折算规则上传网页——消息带 `origin=local_window` 标注（网页渲染“本机窗口”徽标）并逐条带幂等键 uuid；每会话第一条提示是中性说法（“电脑上的窗口也在继续这条对话，这里会跟着显示它新写的内容”），靠 uuid 去重做到每条对话只出现一次。代理重启期间电脑上写的内容也不会丢：重连后读记录文件尾部（最近 200 条 / 256 KiB）断档补齐，已有的不重传（服务器按 uuid 去重）。本地审计记 `watch.foreign_write` 与 `follow.sync`。

两边不能同时写（单写者，票 33 立的规矩，票 64 补两条守卫）：

- 电脑上的窗口 60 秒内还在写（且这笔写入不是远程助手自己刚退出的进程留下的）时，网页发话会被拒：页面给出原因、那条消息标“未送达”，也不会在电脑上再起第二个进程；`when_local_active: allow` 可以关掉这层守卫。
- 网页这边的进程空闲时电脑上写了内容，进程的上下文就旧了：下一条网页消息发出前会先原地重启进程（等旧进程退出再 `--resume`，读得到完整记录），模型与推理强度沿用当前取值；审计记 `follow.relaunch`。正在生成的消息不受影响，照旧并入当前轮。

**在网页上继续（票 68；票 73 起由统一发话选路）**：都没在跑的对话（只读跟随行 `view_only=true`、没有进程）在网页统一输入框里发第一句话，前端调 `POST /agent/conversations/{id}/say`，服务器按**谁在驱动**选到路线 `web_resume` 后走 `message.send`（与 `POST /sessions/{id}/messages` 同一通道）——服务器不拦截对只读跟随行发消息，远程助手按“无存活进程的行”自动原地续开（起进程）后投递，这条消息仍过上面的 60 秒守卫（电脑上的窗口 60 秒内还在写就拒绝，页面提示、消息不送达）；没有网页行时先 `POST /agent/sessions/follow` 建只读跟随行。不需要确认弹窗。网页这边在跑时从对话页头部的“⋯”菜单选“在电脑上继续”，会先结束网页这边的进程（`POST /sessions/{网页行ID}/stop`），并提示“网页这边已结束；在电脑上重新打开这条对话即可继续”——Hermes 不能替用户在电脑上开窗口。

**已知限制**（设计如此，文档如实写明）：外部行不注入远程 claude 的上下文，本机旧窗口也看不到网页发出的远程消息；在网页上聊过后要回电脑上继续，先在那边重新打开该会话——没重开的窗口里打字不检测。

**只读跟随（票 65）**：本机对话与可续开列表里电脑上的条目不必接管也能只读跟随（`POST /agent/sessions/follow`；票 68 起点开电脑上的条目或“在网页上继续”时调用，界面不再有单独的“看进展”按钮），内容落在只读跟随行上；清理规则：关联了本机行的跟随行与原本机行同寿（本机行到期时一并删除），没有关联的跟随行按普通已结束会话的规则到期删除（重新打开电脑上的条目时重建行并重新同步尾部），已接管的行回归普通规则。

### 空闲自动退场（票 75）

网页这边的 claude 进程在一轮 `result` 之后若一直空闲，到时限就关 stdin 让进程干净退出（exit 0，research §7）——进程不再无限常驻；对话行**保持空闲**（不标“已结束”），仍在“打开着的对话”组，下一条消息照常自动续开，付一次 CLI 启动固定成本（init ≈3.5 秒，与记录大小基本无关，research §13.13）。计时只在轮边界启动：进行中的一轮绝不触发；期间任何新消息/指令先于到点改变会话状态，到点判定复核不满足即弃权（等价于重置计时）。队列有待发消息、有权限确认在等用户、用户刚点过停止、有待执行的换模型重启或“上下文已旧”时都不退场。

```yaml
sessions:
  idle_exit_minutes: 10   # 一轮结束后空闲多少分钟自动退场；0 = 关闭该功能（保持常驻）；负数按 0 处理
```

整段不写取默认 10 分钟。用户点“结束”仍按老语义把行收敛“已结束”（exited 不带 `reason`）；空闲退场的上报帧带 `reason=idle`，服务器据此把行收敛为空闲而不是已结束（见 `docs/plan/api.md` §7.1 的 `session.state`）。

### 接入 hook（推荐，票 66；hook 随远程助手启停，票 69）

让这台电脑上的 Claude Code 会话把 hook 事件报给 Hermes，同时不让范围外的对话离开电脑：不再需要手工把模板合并进 Claude Code 的设置，由 `hermes-agent --hooks add` 把四条命令型 hook（`UserPromptSubmit`、`PermissionRequest`、`Stop`、`SessionEnd`）合并进用户级设置文件，命令指向本机 `hermes-agent` 可执行文件的绝对路径（带本份 `--config`），经 `hermes-agent --config <agent.yaml> hook <event>` 判断后再转发到 `/api/v1/hooks/{event}`。

1. 在网页创建一把 **hooks 用途**的接入码。
2. 配置接入码：写进 `agent.yaml` 的 `hooks.token`，或运行 `--hooks add` 时按提示粘贴（写进 `hooks.token_file`，缺省 `~/.hermes-agent/hooks_token`，0600）。两处都不打印、不进日志、不进审计，也不会写进 Claude Code 的设置文件。
3. 运行 `hermes-agent --config <agent.yaml> --hooks add`：交互终端先打印目标文件、备份位置与要加的条目，等一行 `y`/`yes` 确认后才写；stdin 不是终端时须加 `--yes`，否则只打印计划并退出码 2。目标文件是 `CLAUDE_CONFIG_DIR` 非空时的 `<CLAUDE_CONFIG_DIR>/settings.json`，否则 `~/.claude/settings.json`（不存在则新建）。只增删自己的四条（命令串指向本机 `hermes-agent` 且 `--config` 与本次配置相同；票 69 起按配置区分，其他配置或其他工具的条目一概不碰），其余键原样保留——整份文件按规范格式重排，原件先备份到 `~/.hermes-agent/backups/claude-settings.<YYYYMMDD-HHMMSS>.json`（0600，目录 0700），再以同目录临时文件 + rename 原子写入；备份目录只保留最近 10 份。真的写入了设置文件就记录用户意愿（`~/.hermes-agent/hooks_setup.json`，票 69 起按配置路径分键）：`--hooks add` 记“同意”，`--hooks remove` 记“不同意”，首次启动的询问也记。
4. `hermes-agent --config <agent.yaml> --hooks status` 看状态：已加/未加（每个事件的条目数，只数本配置的）、条目指向的可执行文件在不在（路径变了会提示重跑 `add`）、接入码是否已配置及其来源、允许的文件夹清单；末尾两行是运行状态（`运行状态: 运行中` / `运行状态: 未运行`，运行锁探测，帮用户分清“条目在但没上报”是远程助手没在运行）与其他配置的 Hermes 条目计数。`--hooks remove` 只删本配置的条目（交互确认，非交互加 `--yes`）。`--hooks add/remove/status` 不需要代理 Token、不连服务器。
5. 没有接入码时 `--hooks add` 不写条目（否则每个事件都会转发出一次失败）：交互时提示粘贴并校验 `hermes_` 前缀，非交互时退出码 2 并说明去网页创建。设置文件带注释、尾逗号等不是严格 JSON 的内容时不硬改：退出码 2，打印四条配置让用户手工粘贴。

**hook 随远程助手启停（票 69，ADR-0019）**：

- **正常退出撤掉，启动按意愿加回**：远程助手正常退出（Ctrl+C、被系统正常结束）时，先停掉自己起的对话，再把本配置的四条条目从设置文件里撤掉（其他 hook 不动）；下次启动时按意愿记录加回——记录说“同意”且接入码在才加，条目已是最新就不写、不产生备份。票 66 时期手工 `--hooks add` 留下的条目视同已同意，补记意愿、不再询问。
- **异常退出由运行锁兜住**：崩溃、被任务管理器强制结束、断电、Windows 关窗口/注销/关机都来不及撤除，条目会留在设置文件里。转发 hook 被拉起时先探测运行锁（`~/.hermes-agent/locks/<配置路径哈希>.lock`，运行中的远程助手独占持有，进程一消失由操作系统释放）：锁没被持有就是没在运行——不上报、不连服务器，stderr 一行说明后直接放行（退出码 0）；判断不出照常转发。下次启动加回时命中“已是最新”，不写设置文件。
- **撤掉之后受影响的是什么**：远程助手自己起的对话不受影响（先在 3 秒内停掉，且带标记不上报）。用户自己开的对话在远程助手退出后不再经过 Hermes——审批卡回到 Claude Code 自己的弹窗、值守不再挂起、已排队的留话等远程助手下次启动后那个会话再结束一轮才送达；进行中的转发请求由独立的转发进程完成、不打断。
- **同一配置防重复启动**：锁按配置路径算，同配置再起一个会打印“已有同配置的远程助手在运行”并退出；不同配置可以各跑各的——条目与锁都按配置分，一份退出只撤自己配置的条目，碰不到另一份的。

规矩：

- **只对允许的文件夹生效**：转发 hook 按 hook 输入的 `cwd`（缺失用 `CLAUDE_PROJECT_DIR`）与 `agent.yaml` 的 `folders` 比对（与服务器、代理同一把尺子），范围外不联网、不落审计，本机照常弹窗。远程助手自己起的会话带 `HERMES_AGENT_SESSION=1` 标记，转发时直接放行、不重复上报。
- 转发失败（Hermes 不可达、超时、非 2xx、回应不是 JSON 对象）一律放行、不重试，记本机审计 `hook.relay_failed` 与 stderr 一行；退出码恒为 0，不会拦住 Claude Code 的调用。
- **远程助手没在运行时不上报**（票 69）：见上面的运行锁。审批卡、值守挂起、留话的送达都只在远程助手运行时可用；范围外的对话不受影响，本机照常弹窗。
- 第一次启动时如果没有加过 hook 也没有记录过选择，交互终端会问一次要不要接入（选择记在 `~/.hermes-agent/hooks_setup.json`，票 69 起按配置路径分键）；stdin 不是终端时只打印一句提示，不写记录。
- 范围内的会话一经上报，服务器会自动为它建/复用只读跟随行（票 66 方案 E），不用在网页上点“看进展”。
- **已知限制（票 69）**：两台远程助手的允许的文件夹重叠时，同一条对话的同一事件会被各转发一次、服务器按接入码各记一行（不去重）：入口记录、提醒、审批卡都可能出现两份。部署时不要让两台远程助手的允许的文件夹重叠；要真正解决（服务器去重）另立票。

`agent.yaml` 的 `hooks` 段：

```yaml
server: "wss://<域名>"        # 与控制台同一个域名
hooks:
  token: "<hooks 用途的接入码>"  # 明文；不参与代理通道自己的接入码
  token_file: ""              # 可选：接入码文件路径，缺省 ~/.hermes-agent/hooks_token（0600）
security:
  server_fingerprint: ""      # 可选：私有 CA/自签证书时填 SHA-256 指纹做钉扎
```

**立即送达与自动接收（票 69）**：插话经 Claude Code 的会话收件箱立即送达，要求电脑上的 Claude Code ≥ 2.1.234（原生 Windows 的门槛；macOS/Linux 是 2.1.224）。版本不够或拿不到收件箱地址时自动退回“一轮结束时送达”，界面如实显示；要启用就在电脑上跑 `claude --version` 核对，不够由用户自己升级（Hermes 不代劳）。“自动接收”只对远程助手自己起的对话生效：并进它起进程时那份只对该进程生效的临时设置，不写这台电脑的任何设置文件；用户自己开的窗口不带这份设置。无论哪边，收件箱消息都不能替用户批准权限，该弹的权限确认照常弹。

### 通道：TLS 与证书指纹

- 代理连**非本机回环地址**（不是 `localhost`/`127.0.0.1`/`::1`）一律要求 `wss://`，明文 `ws://` 直接拒绝；本机回环保留明文（本地开发）。
- 公网自签/私有 CA 部署建议配 `server_fingerprint`：填服务器证书的 SHA-256 指纹后，代理只信任这张证书（任何 CA 签发的其他证书一律拒绝）。取指纹：`openssl s_client -connect host:443 </dev/null 2>/dev/null | openssl x509 -fingerprint -sha256 -noout`。

### 子进程最小权限

远程会话的 claude 子进程环境按 `env_allow` 白名单传递（默认基线见 `research/cli-capabilities.md` §12.3），`AWS_*`、`GITHUB_TOKEN`、`DATABASE_URL` 等用户密钥**不再继承**；代理固定注入 `DISABLE_AUTOUPDATER=1` 与 `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1`（让 claude 自己派生的命令也二次剥离凭据）。

MCP 隔离：`mcp` 为空（默认）时远程会话带 `--strict-mcp-config --mcp-config <空文件>` 启动，不加载本机任何 MCP 服务器（含插件）。**企业部署注意**：工作站若下发了企业级 `managed-mcp.json`，`--strict-mcp-config` 可能导致 claude 启动即退出——这类机器请显式列出 `mcp` 允许清单或暂缓升级代理。

### 急停与审计

```bash
hermes-agent --pause    # 一键急停：运行中的代理立即拒绝远程指令并打断全部对话
hermes-agent --resume   # 解除急停
```

急停不需要 `--server`/`--token`，代理没在跑也能预先布防；代理以入口门 + 1 秒轮询察觉哨兵文件。每次远程发起的动作（建会话/发消息——票 68 起也可落在只读跟随行上/续开/打断/停止/权限请求与决策/本机策略拒绝/急停/插话的入口门 `instruction.interject`，票 67；票 73 统一发话选到指令路径时仍是 `instruction.interject`，选到网页路径时仍是 `message.send`，代理不知道 `say`）与跟随动作（本机窗口批次 `watch.foreign_write`、尾部同步 `follow.sync`、上下文旧了的重启 `follow.relaunch`、转发 hook 把带指令的 Stop 回应交给 Claude Code `hook.instruction_delivered`，票 67；插话的收件箱投递尝试 `instruction.deliver`——记走了收件箱还是退回 hook 通道及原因，不含地址、令牌与正文，票 69）都追加写入本机审计文件 `~/.hermes-agent/audit.jsonl`（仅追加、0600），来源 IP 由服务器透传。

### 设备配对与签名门禁（票 24）

- `require_signed` 默认 `all`：**未配对任何设备时，远程助手拒绝一切控制指令与权限批准**（错误帧 `pairing_required`），网页提示去电脑配对——这是安全默认。插话同样要签名（票 67：插话经远程助手往返验签后才在服务器入队，ADR-0018）。档位含义：`all` 全部指令+全部批准；`write_and_approve` 全部批准、允许未配对设备发只读聊天；`red_only` 仅红色批准；`off` 不要求（仅本机测试/显式降级）。
- 配对只能在电脑与网页之间完成，**配对码绝不上传服务器**：电脑运行 `hermes-agent --pair` 打印配对串（`hermes-pair:v1:<指纹>:<配对码>`，5 分钟有效、5 次失败锁定），网页“设置 → 设备配对与安全”粘贴后完成双向 HMAC 校验。服务器只转发信封，不存任何密钥。
- 设备管理在本机：`hermes-agent --devices` 列出已配对设备，`hermes-agent --revoke-device <id>` 撤销（运行中的代理每次校验重读清单，**立即生效、无需重启**）；网页上的设备清单只读。
- **浏览器 WebCrypto 要求安全上下文**：`crypto.subtle` 只在 `https://` 或 `localhost` 可用。局域网手机访问必须配置 HTTPS（自签证书 / Caddy / Tailscale），明文 `http://192.168.x.x` 无法配对也无法签名——网页会明确提示改用 HTTPS。
- 失败留痕：指令/批准验签失败时代理记本机审计（`invalid_signature` / `invalid_approval`），并把错误帧回给服务器；服务器记警告并尽力而为给用户发一条安全提醒。

### 服务器侧限流与"停止全部"

- 服务器审计自票 67 起会写入 `instruction.created`（插话入队后，Meta 记 `via=interject`、代理公开 ID 与本机行 ID；该动作此前只在词汇表里，从没有代码写过）。票 73 统一发话选到指令路径时沿用这条服务器审计（同一 `instruction.created`）；选到网页路径时不建指令，审计仍在代理的本机审计 `message.send`（见上）。

- 每用户对"新建远程会话 / 续开 / 发消息 / 统一发话"限流（令牌桶，默认每分钟 60 次、突发 20，共享同一个桶），超限回 `429 rate_limited`；服务器 YAML 用 `agent.rate_limit_per_minute` / `agent.rate_limit_burst` 调整（0 = 关闭）。打断与"停止全部"是安全操作，不限流。
- 网页会话页有"停止全部远程对话"按钮：一次性给名下全部活跃远程会话下发停止。
### 5.1 高危操作邮箱验证（Step-Up，票 26）

票 26 的二次验证：远程操作、批准权限（`allow`/`answer`）、创建接入码、修改密码前，当前登录必须先收一次邮箱验证码解锁。`deny`、打断/停止会话、只读查看与退出登录永远免拦截。

| 配置键 | 默认 | 说明 |
|---|---|---|
| `auth.step_up.enabled` | `true` | 总开关；没有可用 SMTP 时装配层自动关闭并打 WARN |
| `auth.step_up.unlock_ttl` | `30m` | 解锁有效期，滑动续期：每次通过守卫的高危操作延长到“现在 + 本值” |
| `auth.step_up.code_ttl` | `10m` | 验证码有效期 |
| `auth.step_up.resend_cooldown` | `60s` | 同一登录两次发码的最小间隔 |
| `auth.step_up.max_attempts` | `5` | 10 分钟滚动窗口内连续输错的上限 |
| `auth.step_up.lock_duration` | `30m` | 达到上限后高危功能的锁定时长 |

环境变量覆盖沿用 `HERMES_` 前缀，例如 `HERMES_AUTH_STEP_UP_ENABLED=false`、`HERMES_AUTH_STEP_UP_UNLOCK_TTL=30m`。

- **必须有 SMTP**：验证码只发邮件。未配置 `mail.smtp.*` 且没有注入发信渠道时，服务会把守卫安全降级为关闭并记录 WARN——这是为了让部署失误不至于把管理员锁在门外。要启用二次验证，请先确认 `mail.smtp.host/port/from` 与加密方式可用，并实际收到过注册/找回邮件。
- **锁定策略**：账号级累计输错达到 `max_attempts` 后烧毁当前验证码、锁定高危功能 `lock_duration`、发安全告警邮件；期间发码与验证都返回 429 `step_up_locked`，并带 `meta.retry_after`。失败计数与锁定时间在数据库里（`users.step_up_fail_count`、`users.step_up_locked_until`），重启服务不会清零。
- **解锁态绑定登录**：存在 `login_sessions.step_up_verified_until`，换设备、新登录、登出、到期或主动上锁立即失效；refresh 轮换会把状态带到同一登录族的新行。
- 前端遇到 403 `step_up_required` / 429 `step_up_locked` 会弹出统一的“邮箱安全验证”窗口，验证通过后自动重试原请求；设置页在已解锁时显示剩余时间与“立即锁定”。

### 5.2 异地登录地区守卫（票 25）

每个账号只保留一个可信地区（默认城市级）。口语：跨城市登录先收一次邮箱验证码，验证通过后替换可信地区，并把其他设备上的登录全部下线。

**准备离线地区库。** 数据文件约 11 MB，**不入 git**。按部署方式二选一：

- **Docker（开箱即用）**：镜像已内置固定版本的 `/app/ip2region_v4.xdb`（文件随仓库提交在 `etc/ip2region_v4.xdb`，构建阶段 COPY 进镜像、不再依赖构建期外网下载——`# syntax=` 前端镜像在直连 docker.io 受限的网络里拉不下来，2026-12-14 实测），**不需要下载、也不需要挂卷**。`auth.region_guard.geoip_db` 留空即可：服务按 `/app/ip2region_v4.xdb` → 相对进程工作目录的 `data/ip2region_v4.xdb` 顺序查找，命中即用并在启动日志写明实际路径；都不存在时守卫安全降级为关闭并打 WARN（绝不拒绝启动）。
- **非 Docker 安装**：部署者下载后配置绝对路径。需要 IPv6 时再下载 `ip2region_v6.xdb`（可选）。

```bash
mkdir -p /var/lib/hermes
# 固定提交 + 校验值：与 Dockerfile 内置的是同一份内容。
curl -L -o /var/lib/hermes/ip2region_v4.xdb \
  https://raw.githubusercontent.com/lionsoul2014/ip2region/90ffc814a235c539d554a55fa01593769cbecf1f/data/ip2region_v4.xdb
echo "a29fb3e8b204dfdf45b9bc082e12845b5eaac18cd467849d2888baa9fde383c8  /var/lib/hermes/ip2region_v4.xdb" | sha256sum -c -

# IPv6（可选）
curl -L -o /var/lib/hermes/ip2region_v6.xdb \
  https://raw.githubusercontent.com/lionsoul2014/ip2region/master/data/ip2region_v6.xdb
```

**升级地区库。** 非 Docker：用新文件替换 `geoip_db` 指向的文件并重启服务（解析器在启动时加载）。Docker：下载新版覆盖仓库里的 `etc/ip2region_v4.xdb`，同步更新 `etc/ip2region_v4.xdb.sha256`（有测试钉住两者一致），重新构建镜像；不要手工替换运行中容器里的文件，否则重建后丢失且不可复现。

服务端 YAML：

```yaml
auth:
  region_guard:
    enabled: true
    geoip_db: /var/lib/hermes/ip2region_v4.xdb
    geoip_db_v6: ""              # 可选
    granularity: city            # city（默认）| province
    code_ttl: 10m
    resend_cooldown: 60s
    max_attempts: 5
    lock_duration: 30m

server:
  trusted_proxies:
    - 172.16.0.0/12              # Traefik/反向代理所在网段
```

完整键与逐行说明见 `etc/config.example.yaml` 与 `etc/config.production.yaml.example` 的 `auth.region_guard`、`auth.step_up` 两段（默认值与下表一致）。

| 配置键 | 默认 | 说明 |
|---|---|---|
| `auth.region_guard.enabled` | `true` | 总开关；缺地区库、加载失败或没有 SMTP 时装配层自动关闭并打 WARN |
| `auth.region_guard.geoip_db` | `""` | IPv4 xdb 路径；留空时依次查找内置 `/app/ip2region_v4.xdb` 与 `data/ip2region_v4.xdb`（非 Docker 请填绝对路径） |
| `auth.region_guard.geoip_db_v6` | `""` | IPv6 xdb 绝对路径，可选 |
| `auth.region_guard.granularity` | `city` | `city` = 国家/省份/城市；`province` = 国家/省份 |
| `auth.region_guard.code_ttl` | `10m` | 验证码有效期 |
| `auth.region_guard.resend_cooldown` | `60s` | 两次发码最小间隔 |
| `auth.region_guard.max_attempts` | `5` | 10 分钟滚动窗口内连续输错的上限 |
| `auth.region_guard.lock_duration` | `30m` | 达到上限后的登录锁定时长 |

环境变量覆盖沿用 `HERMES_` 前缀，例如 `HERMES_AUTH_REGION_GUARD_GEOIP_DB=/var/lib/hermes/ip2region_v4.xdb`。

- **反向代理必须配 `server.trusted_proxies`**：地区判断用的是 `contextx.IP`（Gin 的 `ClientIP`），只有来自可信代理网段的 `X-Forwarded-For` / `X-Real-IP` 才会被采用。留空时所有请求都按直连对端地址记录——在 Traefik/Nginx 之后会把每个用户都看成代理的地址，地区守卫失效。配置后用日志里的 `client_ip` 核对一次真实客户端地址。
- **锁定策略**：账号级 `users.region_fail_count` 在 10 分钟滚动窗口内达到 `max_attempts` 后烧毁验证码、把 `users.region_locked_until` 置为“现在 + `lock_duration`”、发安全告警邮件；锁定期登录与验证都返回 429 `region_locked` 并带 `meta.retry_after`。计数与锁定时间在数据库里，重启服务不会清零；到期自动恢复。
- **验证通过后的行为**：可信地区直接替换为新城市（查不到归属地的 `unknown` 不写入），该账号的全部其他登录被吊销（`revoke_reason=region_changed`），并发“登录地区已变更”通知邮件；新登录同时获得 5.1 的高危操作解锁态（邮箱刚刚验证过，不再重复要码）。
- **内网与回环**：`127/8`、`10/8`、`172.16/12`、`192.168/16`、`169.254/16`、`::1`、`fc00::/7` 与链路本地地址直接放行，且绝不覆盖可信地区。
- **安全降级**：缺 `geoip_db`、数据库加载失败或没有可用 SMTP 时，守卫自动关闭并打 WARN——部署失误不应把管理员锁在门外。

### 5.3 远程代理 WebSocket 部署（同域名、同证书）

远程代理的 WebSocket 端点 `GET /api/v1/agent/ws` 与 Web 控制台走**同一域名、同一张证书**：现有 Ingress（`spec.rules[].http.paths[]` 的 `path: /` + `spec.tls[].secretName`，例如 `hermes-podcode-crt`）已经覆盖它。**不需要**单独申请证书、单独域名或额外 Ingress 路由——Traefik 的 HTTP 路由原生支持 WebSocket 升级，同一 router 自动处理 `Upgrade` 头，无需额外注解；证书 SAN 只需包含该域名。

两个必须项：

1. **代理必须用 `wss://`**。票 23 起，代理拒绝非本机回环地址的明文 `ws://`；`server: https://…` 会被归一成 `wss://…/api/v1/agent/ws`，直接写 `wss://` 更直观。
2. **反向代理读超时要大于聊天等待窗口**。沿用第 1 节的约定：Traefik `transport.respondingTimeouts.readTimeout` ≥ `hooks.wait_seconds` + 30 秒（默认 ≥ 330s）。代理每 30 秒发送一次保活 ping，能让空闲连接穿越更短的 idle 超时，但挂起中的权限请求仍受读超时约束，所以这条不能省。

代理侧最小配置（完整键清单与注释见仓库 `etc/agent.example.yaml`）：

```yaml
server: "wss://<域名>"        # 与控制台同一个域名
hooks:
  token: "<hooks 用途的接入码>"  # 票 66：转发 hook 用；不参与代理通道自己的接入码
  token_file: ""              # 可选：接入码文件路径，缺省 ~/.hermes-agent/hooks_token（0600）
security:
  server_fingerprint: ""      # 可选：私有 CA/自签证书时填 SHA-256 指纹做钉扎
```

连通性自检（在代理所在电脑执行）：

```bash
curl -i "https://<域名>/api/v1/agent/ws"
```

返回 `426 Upgrade Required` 或 `400 Bad Request` 都说明升级端点可达（普通 HTTP 请求本来就不会完成 WebSocket 握手）；`404`/`502` 才说明路由或后端有问题。
