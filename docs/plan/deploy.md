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

## 4. 暴露面

- `/swagger/*any` 默认不挂载（`server.docs_enabled`，默认 false）。公开部署保持关闭；要看文档用 `api.md` 或在管理网段临时开启。
- `/healthz`、`/readyz` 无需认证，内容只有状态——可以放行监控探针，不必隐藏。
- 其余接口全部要求 Bearer 凭证；API Token（`hermes_` 前缀）只能上报 hook 接收接口，Access Token 不能。
