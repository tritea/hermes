# 02: 配置与密钥

**What to build:** 部署者写一份 `etc/config.yaml`（或用 `HERMES_` 环境变量覆盖），服务启动时全部加载并校验：JWT 签名密钥、主加密密钥存在且长度足够；`public_url` 是带 HTTPS 的绝对地址；要求邮箱验证时 SMTP 必须配置。缺了直接报错退出，错误信息指明缺哪一项。命令行三个子命令（serve、migrate、admin）都能拿到同一份配置。

**Blocked by:** 01.

**Status:** ready-for-agent

- [ ] 配置键与 `system-design.md` 第 5 节一致，环境变量 `HERMES_AUTH_JWT_SECRET` 等覆盖生效（表驱动测试覆盖）
- [ ] 启动校验：签名密钥和主密钥长度不足、`public_url` 非 HTTPS 绝对地址、SMTP 缺失，各自给出明确的中文错误
- [ ] `etc/config.example.yaml` 完整，注释与 `tech-doc.md` 3 节一致
- [ ] 假时钟 `pkg/clock` 就位，等待窗口等测试用它控制时间
- [ ] 日志为 `log/slog` JSON，带 request_id；数据库日志不输出参数值
