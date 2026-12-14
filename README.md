# Hermes

Hermes 把本机 Claude Code 的 Hook 事件接到你自己部署的公网服务上。离开电脑后，用手机浏览器就能处理权限确认、回答提问、审批计划，给正在运行的会话补充指令，并收到工作结束提醒。装上远程助手（hermes-agent）后，还能在手机上**新建和继续电脑上的 Claude Code 对话**。

它不改动你的项目：Hook 方式只需要把一段配置粘进 Claude Code 的设置文件；远程助手是一个可选的本机小程序，只在你配置的目录白名单里工作。

## 能做什么

- **远程处理权限确认**：看到完整命令、工作目录、来源接入；可以同意、拒绝并附言、拒绝并停止，或交回本机处理。
- **回答提问、审批计划**：Claude Code 的提问和计划模式请求会渲染成表单或计划全文，直接在网页上作答。
- **离开电脑也不漏事**：请求等待期间通过网页实时、邮件和浏览器推送提醒你；默认最长等 5 分钟，超时自动回到本机确认界面，**不会替你同意**。
- **一轮结束后的追问**：一轮工作结束时收到提醒；在追问窗口内写下指令，Claude 会继续做，而不是停下。
- **给会话排队指令**：不在追问窗口时，指令会排队，在下一个可送达的时机交给 Claude。
- **远程对话（需装远程助手）**：在网页新建对话、续开电脑上的历史对话、或接管正在本机跑的对话；流式回显、工具过程、权限审批全部在对话窗口内完成，可随时打断。
- **历史与统计**：按状态、类型、工具、接入、日期筛选请求，查看等待时长、超时率、本地先处理率，并导出 CSV。
- **安全边界**：远程对话需要「网页登录 + 已配对设备密钥 + 30 分钟内的邮箱验证码」三重凭据；高危操作强制审批；管理员看不到其他用户的内容；请求正文加密存储，默认 7 天后清除。

使用前需要准备：

- Claude Code **2.1.85 或更高版本**；
- 一台能跑 Docker 的公网服务器；
- 一个域名，以及能终止 HTTPS 的反向代理（Traefik、Caddy、Nginx 等）；
- 一个 SMTP 账号，用于注册验证码、找回口令、通知邮件和异地登录/高危操作二次验证。

---

## 1. 部署服务

### 1.1 准备反向代理

Hermes 自己只监听 HTTP 8080，HTTPS 由反向代理终止。

- 配置里的 `server.public_url` 必须填 `https://` 开头的对外地址，邮件和推送里的链接都以它为准。
- 反向代理的**读取超时必须至少 330 秒**（默认等待窗口 300 秒 + 30 秒余量），推荐 600 秒或直接关闭读超时。否则挂起中的 hook 调用会被代理掐断，远程确认就失效了。
- **不要在 Hermes 前面放 CDN**：限流按地址计、审计记录 IP、挂起的长连接都会受影响。
- 让反向代理把真实客户端 IP 传给 Hermes，并设置 `server.trusted_proxies`（例如反向代理和 Hermes 在同一台机器时填 `127.0.0.1/32`；k3s 里的 Traefik 填 Pod/Service 网段）。未受信任来源的转发头会被忽略。

Nginx 的最小配置示例：

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_read_timeout 600s;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

### 1.2 用 Docker Compose 启动

编辑仓库里的 `docker-compose.yml`，至少填好下面这些环境变量：

| 变量 | 必填 | 说明 |
|---|---|---|
| `HERMES_SERVER_PUBLIC_URL` | 是 | 对外 HTTPS 地址，例如 `https://hermes.example.com` |
| `HERMES_AUTH_JWT_SECRET` | 是 | 登录令牌的签名密钥，至少 32 字节随机串；泄漏后别人可以伪造登录 |
| `HERMES_CRYPTO_MASTER_KEYS_K1` | 是 | 正文加密主密钥，32 字节随机值的 base64；泄漏后别人可以解密正文 |
| `HERMES_CRYPTO_ACTIVE_KEY` | 是 | 当前使用的主密钥编号，首次部署填 `k1` |
| `HERMES_MAIL_SMTP_HOST` | 是 | SMTP 主机 |
| `HERMES_MAIL_SMTP_PORT` | 是 | 端口，STARTTLS 一般 587，隐式 TLS 一般 465 |
| `HERMES_MAIL_SMTP_USERNAME` | 是 | SMTP 用户名 |
| `HERMES_MAIL_SMTP_PASSWORD` | 是 | SMTP 口令 |
| `HERMES_MAIL_SMTP_FROM` | 是 | 发件人，例如 `Hermes <no-reply@example.com>` |
| `HERMES_MAIL_SMTP_ENCRYPTION` | 是 | `starttls`、`smtps` 或 `none` |
| `HERMES_SERVER_TRUSTED_PROXIES` | 否 | 可信反向代理网段，逗号分隔 |
| `HERMES_DATABASE_DRIVER` | 否 | `sqlite`（默认）或 `postgres` |
| `HERMES_DATABASE_DSN` | 否 | SQLite 建议显式填 `/data/hermes.db`；PostgreSQL 填 `postgres://...` |
| `HERMES_REGISTRATION_MODE` | 否 | `open`（默认）或 `closed`；首个管理员存在前注册一律关闭 |
| `HERMES_SETUP_CODE` | 否 | 固定首次初始化码；不填则每次启动随机生成并打印在日志 |
| `HERMES_WEBPUSH_VAPID_PUBLIC_KEY` / `_PRIVATE_KEY` / `_SUBJECT` | 否 | 浏览器推送所需；不配则无法开启推送 |
| `HERMES_HOOKS_GRACE_SECONDS` | 否 | 通知延迟，默认 15 秒 |
| `HERMES_HOOKS_WAIT_SECONDS` | 否 | 请求最长等待，默认 300 秒 |
| `HERMES_HOOKS_FOLLOWUP_SECONDS` | 否 | 追问窗口，默认 60 秒 |

生成两个密钥：

```bash
openssl rand -base64 48   # HERMES_AUTH_JWT_SECRET
openssl rand -base64 32   # HERMES_CRYPTO_MASTER_KEYS_K1
```

然后执行迁移并启动：

```bash
docker compose run --rm hermes migrate
docker compose up -d --build
```

`docker-compose.yml` 默认把端口绑在 `127.0.0.1:8080`，让反向代理指向这里即可。如果直接使用现成镜像，把 compose 文件里的 `build: .` 换成 `image: tritea/hermes:latest`。

配置缺必填项时服务会拒绝启动，并在日志里指出缺的是哪一项。

> 也可以不用环境变量，把 `etc/config.example.yaml` 改成 `config.yaml` 放进数据卷（容器里的 `/data/config.yaml`），程序会自动发现。环境变量优先于配置文件里的同名键。

### 1.3 首次初始化

服务第一次启动时，日志里会打印初始化码和配置页地址：

```bash
docker compose logs hermes | grep 首次初始化
```

输出形如：

```text
首次初始化：访问 https://hermes.example.com/setup ，初始化码：7K3M9Q2A
```

打开 `https://你的域名/setup`，填入：

1. 初始化码；
2. 首个管理员的邮箱和口令；
3. 注册方式（开放注册 / 关闭注册）；
4. SMTP 信息（如果环境变量里已经配好，可以不改）。

提交后会创建首个管理员并直接登录，初始化码同时作废。重启服务后不会再生成新的初始化码。

如果更习惯命令行，也可以创建首个管理员：

```bash
echo "你的口令" | docker compose exec -T hermes hermes admin user add \
  --email you@example.com --role admin --password-stdin
```

命令行创建的用户直接是「已验证 + 已启用」状态。首个管理员存在之前，网页注册始终关闭，防止陌生人抢注。

### 1.4 升级

```bash
# 先备份数据库
docker compose cp hermes:/data/hermes.db ./hermes-backup.db

# 更新镜像或代码后，先迁移，再重建服务
docker compose run --rm hermes migrate
docker compose up -d
```

重启会把正在挂起的请求作废并回空回应，让本机重新显示确认界面。建议挑没有待处理请求的时间升级。

---

## 2. 接入 Claude Code

### 2.1 创建接入

1. 登录网页，打开左侧「接入」。
2. 点「创建接入」，给这台机器起个名字，例如「台式机」。
3. 选择要接入的事件，默认全选：
   - **权限确认**：权限请求、提问、计划审批都走这里；
   - **工作结束**：一轮工作结束后提醒你，并打开追问窗口；
   - **本地提交提示词**：必选项，用于记录本机活动、带走排队指令；
   - **会话结束**：记录会话结束时间。
   - **附加提醒（可选）**：工作异常结束提醒、本机确认等待提醒。它们只提醒、不能远程决策。
4. 创建成功后，页面会显示**接入密钥**和**已经填好密钥的 hook 配置**。密钥只显示这一次，服务端只保存散列，关掉页面后无法再次查看；丢了只能新建一条接入。

### 2.2 把 hook 配置放进 Claude Code

把页面生成的配置合并进下面其中一个文件：

- **用户级（推荐，所有项目生效）**：`~/.claude/settings.json`
  - Windows：`C:\Users\<你的用户名>\.claude\settings.json`
- **项目级（只对当前项目生效）**：项目里的 `.claude/settings.local.json`
  - 不要写进会提交到版本库的 `settings.json`，否则接入密钥会跟着代码泄漏。

如果文件里已经有 `hooks`，把生成的对象合并进对应事件的数组，不要整份覆盖。

保存后如果 hook 没有立即生效，重启 Claude Code。验证方法：让 Claude Code 执行一个需要确认的命令，网页收件箱里应该出现这条请求；如果在 15 秒内回到本机点掉它，就不会发通知。

> API Token 可能被 Claude Code 自己读到。它只能上报事件，不能做决策，但可以伪造事件。建议每台机器单独创建接入、起可辨认的名字，不再使用时立刻吊销。

### 2.3 值守模式

值守模式是每个接入上的一个开关，适合「人离开电脑、但还想接住工作结束」的场景：

- **关闭（默认）**：一轮工作结束立即放行，不发提醒。
- **开启**：结束事件会挂起一段时间（15–600 秒，默认 60 秒）并发提醒；你在这段时间里下指令，Claude 会直接继续做。
- 回到电脑前记得关掉，避免不必要的等待。
- 开关和挂起时长保存后立即生效，不需要重启 Claude Code。

「接入」页面还可以单独关闭某个事件的接入。未接入的事件不会写进 hook 配置；即使本机发来，服务端也直接交回本机处理。

---

## 3. 远程助手：出门在外继续电脑上的对话

远程助手（`hermes-agent`）是装在**要被远程控制的那台电脑**上的小程序：它连回你的 Hermes 服务器，按你配置的目录白名单托管 Claude Code，让网页可以新建对话、续开历史对话、接管本机正在跑的对话。所有安全判定都在本机配置里，网页和服务器改不了。

### 3.1 安装与最小配置

```bash
go build -o hermes-agent ./agent        # 在仓库根目录构建（Windows 用 hermes-agent.exe）
```

写一个本机配置文件（完整模板见 `etc/agent.example.yaml`，每个键都有注释）：

```yaml
server: "wss://hermes.example.com"      # 必须 wss://（非本机回环地址拒绝明文）
token: "hermes_..."                     # 网页「接入码」页创建，用途选「远程助手」（agent）
folders:                                # 允许远程工作的目录（含全部子树，本机权威）
  - "C:/workspace"
```

启动：`hermes-agent --config agent.yaml`。Windows 下确保环境变量 `CLAUDE_CODE_GIT_BASH_PATH` 指向 git-bash 的 bash.exe。

首次运行会在 `~/.hermes-agent/` 下生成本机文件：身份密钥（私钥，勿删勿拷）、审计日志、急停哨兵路径等；配对后再加已配对设备清单。每个文件的用途、生成方式和重置方法在 `etc/agent.example.yaml` 里有逐项说明。

### 3.2 配对手机 / 浏览器（每台设备一次）

```bash
hermes-agent --pair      # 打印配对串，5 分钟有效；有效期内重复运行打印同一个码
```

在网页「设置 → 设备配对与安全」粘贴配对串、填设备名。浏览器必须运行在 `https://` 或 `localhost`（浏览器密钥能力的要求）。配对成功后这台设备**永久免配对**：发消息、点「允许」都是后台自动签名，零额外操作。

- `hermes-agent --devices`：查看已配对设备；
- `hermes-agent --revoke-device <设备ID>`：撤销一台（立即生效，无需重启）；
- 配对需要在电脑前操作，这是有意的：物理接触电脑才能登记新设备。

### 3.3 默认安全行为（都可在本机配置调整）

| 机制 | 默认行为 |
|---|---|
| 设备签名 | 所有远程指令和批准必须由已配对设备签名，代理本机验签；未配对浏览器只能看历史、拒绝、停止 |
| 审批范围 | 只有高风险写法必弹审批（递归删除、强制推送、跳过 hooks 提交、`sudo`、写 `.ssh`/`.gnupg`/`.env`/`.claude/settings.json`）；普通命令沿用本机 Claude Code 已有的允许规则。想每条都问：`always_ask: [Bash]`。审批卡上有「本对话内不再询问」（红色操作仍会问） |
| 本机策略 | `mode: off` 拒绝一切远程指令；`observe` 只读；`strict` 高风险一律禁止；`deny` 清单直接拒绝；红色判定在本机 |
| 最小权限 | 远程会话不加载本机任何 MCP 服务器（`mcp:` 可显式放行）；子进程环境按白名单净化，本机密钥不继承 |
| 接管守卫 | 接管本机正在跑的对话前，检查记录文件 60 秒内是否有写入，有则拒绝（防止两边同时写坏记录） |
| 急停 | `hermes-agent --pause` / `--resume`（不需要连接服务器）；暂停时网页显示「已暂停」并禁止发送 |
| 审计 | 每次远程动作（建会话/发消息/批准/打断，含来源 IP）追加写入 `~/.hermes-agent/audit.jsonl`，回答「我不在时远程做了什么」 |

### 3.4 网页侧的两道验证

- **高危操作二次验证**：新建远程对话、发消息、批准权限、给本机对话下指令、设备配对、创建接入码、修改密码，都需要输入一次邮箱验证码；验证一次管 30 分钟（期间自动续期），**退出登录立即失效**；连续错 5 次锁定 30 分钟并发告警邮件。拒绝、打断、停止、查看历史永远不需要。
- **异地登录校验**：换城市登录（默认城市级）不发令牌，先收邮箱验证码；验证通过后登录地替换为新城市，且**其他设备全部下线**；错 5 次锁 30 分钟。内网/回环地址不拦。

服务器配置见 `etc/config.example.yaml` 的 `auth.step_up` 与 `auth.region_guard` 段；Docker 镜像已内置 IP 归属地库，无需额外下载。

---

## 4. 日常使用

### 3.1 收件箱

打开网页默认进入收件箱，待处理的请求和最近的提醒都在这里。

- 请求卡片显示工具名、命令摘要、来源接入、项目、已经等了多久。
- 打开详情可以看到完整命令、工作目录、完整工具输入；高风险写法会用红色标出。
- **同意需要点两次**，同意不是默认按钮；拒绝一步完成。
- 拒绝时可以附一句话，Claude Code 会收到这句话并按它改道。
- **拒绝并停止**会拒绝并中断当前工作。
- **交给本机处理**只是让 Hermes 停止等待，本机的确认界面照常出现，回到电脑前再决定。
- 提问会渲染成单选/多选题；计划审批会显示计划全文。
- 等待超过上限（默认 5 分钟）仍没有答复时，请求自动回到本机界面，不会替你同意。

收件箱下方的「最近提醒」包括：

- 一轮工作异常结束（例如 AI 服务报错）；
- 本机出现了 Hermes 无法代答的确认弹窗。

### 3.2 历史

「历史」页用于回看和统计：

- 按状态（等待中 / 已结束 / 全部）、类型、工具、接入、日期范围、是否高风险、摘要关键字筛选。
- 查看请求数、已决策数、平均等待、超时率、本地先处理率、近似轮次数，以及按接入/项目/工具/状态的分布。
- 导出 CSV，最多 10000 行，不包含加密正文。
- 超过保留期（默认 7 天）的正文会被清除，页面会如实标注「正文已过期清除」，元数据仍然保留。

### 3.3 会话

「会话」页列出每台机器上的 Claude Code 会话，并显示状态：

- **进行中**：正在工作；
- **等待决策**：有请求在等你处理；
- **空闲**：没有在跑，但会话还活着；
- **已结束**：会话已经结束。

打开会话详情可以看事件时间线和指令队列：

- 给会话写一条指令，最多 9000 字。
- 指令会在三个时机送达：追问窗口内直接送达；下一轮结束时带上继续做；下次本机提交提示词时附带。
- 还在排队的指令可以撤销；已送达的不能撤销。
- 会话结束或超过有效期后，未送达的指令自动失效（默认 72 小时）。

### 3.4 设置

「设置」页按用户保存以下内容：

- **通知渠道**：分别开关邮件和浏览器推送；关闭的渠道不再发出通知。网页和 API 是拉取式，不受开关影响。
- **提醒与等待**：通知延迟、请求最长等待、追问窗口、每个通知渠道每小时的通知上限。
- **账号**：修改口令（修改后其它登录全部下线）、切换中英文、退出登录。

### 3.5 通知渠道

- **网页实时**：页面开着时会自动收到新请求和新提醒，不用刷新。
- **浏览器推送**：在「设置」里开启。需要服务端配置 VAPID 密钥、全站 HTTPS，并且浏览器支持推送；iPhone/iPad 需要 iOS 16 以上，先把网页「添加到主屏幕」再开启。推送只含标题、接入名和工具名，不包含详情。
- **邮件**：只发摘要和链接，不包含详情，也没有「点此同意」的链接；要处理必须登录网页。
- **API**：其它客户端可以用登录拿到的 Access Token 调用 `GET /api/v1/events` 做长轮询，拿到新事件后再调用决策或指令接口。

---

## 5. 管理员

管理员登录后左侧会出现「管理员」入口，包含四个页签：

- **用户**：搜索用户、停用/启用、给用户发重置邮件、调整额度。
  - 停用后该用户的登录和接入立即失效，正在挂起的调用立即回空回应，等待中的请求作废。
  - 「重置邮件」发给用户本人，管理员不需要也不知道用户的口令。
  - 额度可以限制单个用户的最大接入数（0–20）和同时挂起数（0–30）。
- **系统**：切换开放注册 / 关闭注册。关闭后新用户无法注册，已有用户不受影响。
- **审计**：按动作过滤。管理员只能看到动作、对象类型、对象编号、IP 和时间，看不到任何内容。
- **统计**：用户数、请求数、当前挂起数。

命令行也能管理用户：

```bash
hermes admin user add --email <邮箱> --role admin|user --password-stdin
hermes admin user list
hermes admin user set-status --email <邮箱> --status active|disabled
```

在 Docker 部署里用 `docker compose exec -T hermes hermes admin ...` 执行。`admin user add` 创建的用户直接是已验证状态。

---

## 6. 配置参考

完整配置项和注释见 `etc/config.example.yaml`，生产样例见 `etc/config.production.yaml.example`。

配置文件查找顺序（不传 `--config` 时）：

1. `etc/config.yaml`
2. `/config/config.yaml`
3. `/data/config.yaml`

优先级：**环境变量 > 配置文件 > 默认值**。任意键都可以用 `HERMES_<键路径大写、层级换成下划线>` 覆盖，例如 `HERMES_AUTH_JWT_SECRET`、`HERMES_HOOKS_WAIT_SECONDS`。

常用配置：

| 配置键 | 默认值 | 说明 |
|---|---|---|
| `server.public_url` | 无（必填） | 对外 HTTPS 地址，必须带 `https://` |
| `server.host` / `server.port` | `0.0.0.0` / `8080` | 监听地址和端口 |
| `server.trusted_proxies` | 空 | 可信反向代理网段；空表示不信任任何转发头 |
| `database.driver` | `sqlite` | `sqlite` 或 `postgres` |
| `database.dsn` | `data/hermes.db` | SQLite 文件路径或 PostgreSQL 连接串 |
| `auth.jwt_secret` | 无（必填） | 至少 32 字节 |
| `auth.access_ttl` / `auth.refresh_ttl` | `2h` / `720h` | 登录令牌有效期，refresh 滑动续期 |
| `crypto.master_keys.<编号>` | 无（必填） | 32 字节 base64 主密钥 |
| `crypto.active_key` | 无（必填） | 当前使用的密钥编号 |
| `mail.smtp.*` | 无（必填） | SMTP 连接信息；也是异地登录与高危操作二次验证的验证码通道 |
| `auth.step_up.enabled` | `true` | 高危操作邮箱二次验证；未配 SMTP 时自动关闭并告警 |
| `auth.step_up.unlock_ttl` | `30m` | 验证一次的有效期（滑动续期）；`0` 最严（每次都要新码） |
| `auth.step_up.max_attempts` / `lock_duration` | `5` / `30m` | 验证码连错上限与锁定时长 |
| `auth.region_guard.enabled` | `true` | 异地登录城市级校验；无 IP 库或无 SMTP 时自动关闭并告警 |
| `auth.region_guard.geoip_db` | 空 | ip2region xdb 路径；Docker 镜像已内置 `/app/ip2region_v4.xdb`，留空即用 |
| `auth.region_guard.granularity` | `city` | `city` 城市级 / `province` 省级 |
| `agent.rate_limit_per_minute` / `_burst` | `60` / `20` | 每用户远程指令限流；0 关闭 |
| `registration.mode` | `open` | `open` 或 `closed` |
| `setup.code` | 空 | 固定初始化码；空表示每次启动随机生成 |
| `hooks.grace_seconds` | `15` | 通知延迟，0–120 秒 |
| `hooks.wait_seconds` | `300` | 请求最长等待，10–540 秒 |
| `hooks.followup_seconds` | `60` | 追问窗口，0–300 秒 |
| `hooks.instruction_ttl_hours` | `72` | 指令有效期，1–720 小时 |
| `hooks.max_holds_per_token` / `_per_user` / `_global` | `10` / `30` / `2000` | 同时挂起上限 |
| `retention.content` | `168h` | 请求与提醒正文保留期 |
| `retention.events` | `168h` | Hook 事件保留期 |
| `retention.sessions` | `720h` | 会话保留期 |
| `retention.audit` | `4320h` | 审计记录保留期 |
| `webpush.vapid_public_key` / `_private_key` / `_subject` | 空 | 浏览器推送；不配则无法开启 |
| `log.level` / `log.format` | `info` / `json` | 日志级别和格式 |

健康检查：

- `GET /healthz`：进程存活；
- `GET /readyz`：数据库可达且迁移是最新的，否则返回 503。

---

## 7. 安全与隐私

- 全站必须走 HTTPS；Hermes 本身不终止 TLS，证书放在反向代理上。
- 注册和登录带有频率限制；口令要求 8–128 个字符，不能与邮箱相同。
- 访问令牌默认 2 小时有效，刷新令牌 30 天滑动续期；修改口令会让其它登录全部下线。
- API Token 只保存散列，明文只在创建时显示一次；它只能上报 Hook 事件，不能读数据或做决策。
- 请求、提醒、指令的正文使用 AES-256-GCM 加密存储，默认 7 天后清除。
- 邮件和浏览器推送只含摘要，不含详情。
- 所有数据按属主隔离；管理员只能看到元数据和审计记录，看不到其他用户的内容。
- 主密钥轮换：在 `crypto.master_keys` 里加一个新编号（如 `k2`），把 `crypto.active_key` 改成 `k2`，重启后执行一次 `hermes reencrypt`。它只重写旧密钥加密的行，可以重复执行。
- 备份数据库时，主密钥也要单独妥善保管。丢失全部主密钥后，已有正文无法恢复；主密钥泄漏则等于正文泄漏。
- 远程助手（hermes-agent）的对话需要三重凭据：网页登录、已配对设备密钥签名、30 分钟内的邮箱验证码；三者相互独立，被盗一样都进不来。
- 远程对话的策略权威在本机：白名单、审批范围、MCP 隔离、环境净化、急停与审计都在代理配置里，网页与服务器改不了。
- 高危操作（新建远程对话、批准权限、创建接入码、改密码等）的邮箱验证码只存散列、只发邮箱；连续错 5 次锁定并发告警邮件。
- 异地登录（默认城市级）需邮箱验证码解锁，验证通过后旧地区设备全部下线；IP 归属地用本地离线库解析，不向第三方查询。

---

---

## 8. 常见问题

**注册页提示「注册当前没有开放」**
先确认是否已经有管理员。没有管理员时注册始终关闭，请用 `/setup` 初始化页或命令行 `hermes admin user add` 创建首个管理员。如果已经有管理员，则是管理员在「系统」里关闭了注册。

**初始化码在哪里？**
未初始化时，服务每次启动都会在日志里打印初始化码。用 `docker compose logs hermes | grep 首次初始化` 查看。也可以设置 `HERMES_SETUP_CODE` 固定它。初始化完成后初始化码永久作废，不再打印。

**手机收不到浏览器推送？**
依次检查：全站 HTTPS；服务端配置了 VAPID 密钥；「设置」里开启了浏览器推送；浏览器允许通知；iPhone/iPad 已把网页添加到主屏幕（iOS 16 以上）。仍然不行时，邮件和网页实时通知不受影响。

**hook 调用总是超时或断开？**
检查反向代理的读取超时是否至少为 `hooks.wait_seconds + 30` 秒，并确认前面没有 CDN 或会切断空闲连接的网关。默认配置下建议读超时不少于 330 秒。

**配对码 5 分钟过期了/忘了保存？**
回到电脑前再跑一次 `hermes-agent --pair`：有效期内会打印同一个配对串，过期才生成新码。配对是每台设备一次，配对成功后不再需要任何配对码；不在电脑旁时无法给新设备配对，这是有意的安全设计。

**新建远程对话没有要求邮箱验证码？**
30 分钟内验证过一次就不会重复要（期间自动续期），退出登录后立即失效。想更严可在服务器配置把 `auth.step_up.unlock_ttl` 调小（如 `10m`），设为 `0` 则每个高危操作都要新验证码。

**忘记管理员口令怎么办？**
如果还有另一个管理员，让其在「用户」页给你发重置邮件；或者用命令行再创建一个管理员：`hermes admin user add --email ... --role admin --password-stdin`。Hermes 不提供查看或直接设置他人口令的功能。

**服务启动时报「有未执行的迁移」？**
升级后先执行 `hermes migrate`（Docker 部署用 `docker compose run --rm hermes migrate`），再启动 `serve`。这是有意设计：迁移没跑完，服务拒绝启动。

**请求详情显示「正文已过期清除」？**
正文按保留期自动清除，默认 7 天。请求的元数据（时间、工具、状态、决策方式等）仍会保留，统计和导出不受影响。

**数据存在哪里？怎么备份？**
默认是 SQLite，文件在数据卷的 `/data` 下（建议显式设置 `HERMES_DATABASE_DSN=/data/hermes.db`）。备份时复制这个文件即可，例如 `docker compose cp hermes:/data/hermes.db ./hermes-backup.db`。升级前先备份，并同时保管好主密钥。

**可以用 PostgreSQL 吗？**
可以。把 `database.driver` 设为 `postgres`，`database.dsn` 填 `postgres://user:pass@host:5432/hermes?sslmode=require`，然后先执行迁移再启动。

**支持哪些浏览器？**
桌面版最近两个大版本的 Chrome、Edge、Firefox、Safari；iOS 16 及以上的 Safari；Android 最近两个大版本的 Chrome。浏览器推送和 PWA 安装需要 HTTPS。

---

## 9. 更多文档

- 配置样例：`etc/config.example.yaml`、`etc/config.production.yaml.example`
- HTTP 接口契约：`docs/plan/api.md`
- 术语表：`GLOSSARY.md`
