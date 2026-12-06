# 02: 首次初始化前端页面

**What to build:** `/setup` 页面：输入初始化码、管理员邮箱与口令、注册方式、SMTP（从配置自动带出，可改）；提交成功后直接登录进入收件箱。未初始化时注册页提示"尚未初始化"并给出配置页链接；初始化后页面显示"已完成初始化"。

**Blocked by:** 01（接口契约见 01 票末尾，前端可先按契约做）。

**Status:** ready-for-agent

- [ ] 路由 `/setup`（公开）；已初始化时进入显示"已完成初始化"与返回登录链接
- [ ] 表单：初始化码、邮箱、口令、确认口令、注册方式（开放/关闭）、SMTP 折叠区（host/port/username/password/from/encryption，从 status 带出；口令留空表示不修改）
- [ ] 提交调用 `POST /api/v1/setup`，成功后保存令牌、启动实时、跳转收件箱；错误码 `invalid_setup_code`/`already_initialized` 有明确提示
- [ ] 注册页：注册关闭且未初始化时，显示"尚未初始化，请先完成初始化"与 `/setup` 链接
- [ ] 中英双语；Vitest 覆盖表单校验、成功跳转、码错误提示、初始化后页面态
- [ ] `npm run test`、`npm run build` 全绿