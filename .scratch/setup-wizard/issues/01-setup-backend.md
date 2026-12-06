# 01: 首次初始化后端（初始化码、状态与提交接口、SMTP 运行时覆盖）

**What to build:** 管理员不存在时，服务提供一次性初始化：启动日志打印初始化码与配置页地址；配置页凭码创建首个管理员、设置注册方式、填写 SMTP（配置已有的自动带出）。初始化完成后接口永久关闭。命令行 `hermes admin user add` 保留。

**Blocked by:** None.

**Status:** ready-for-agent

- [ ] 初始化状态 = 存在至少一个 role=admin 的用户；未初始化时 `GET /api/v1/setup/status` 返回 `{initialized:false, registration_mode_default:"open", smtp:{configured,host,port,username,from,encryption}}`（绝不回传口令）；已初始化时 `initialized:true`
- [ ] 初始化码：未初始化时启动生成（crypto 随机、去除易混字符、8 位），写日志（INFO，含 `public_url + "/setup"`）；可用配置 `setup.code` 固定（环境变量 `HERMES_SETUP_CODE`）；每次重启重新生成
- [ ] `POST /api/v1/setup`：body `{code,email,password,registration_mode,smtp?}`；码错误 403 `invalid_setup_code`（常数时间比较，每 IP 每分钟 10 次；用现有 limiter）；已初始化 409 `already_initialized`；校验沿用邮箱/口令规则；成功创建已验证管理员、按 `registration_mode` 写 system_settings、若有 smtp 则持久化；返回 201 与 `{access_token,refresh_token,user}`；完成后码作废
- [ ] SMTP 运行时覆盖：system_settings 存 SMTP（口令加密），发信时优先用库里的覆盖值、缺项回退配置文件；配置已有 SMTP 时 status 带出（口令显示为已配置，不回传）
- [ ] 测试：状态两态、码错误/过期/限流、已初始化拒绝、创建后 CLI 仍可加用户、SMTP 覆盖生效（假 SMTP）、status 不带口令；`go test -race` 全绿
- [ ] swagger 注解与新模型；api.md 增补 §13 初始化接口

**接口契约（前端按此实现）**

```
GET /api/v1/setup/status →
{ "initialized": false,
  "registration_mode_default": "open",
  "smtp": { "configured": true, "host": "smtp.x.com", "port": 587,
            "username": "u@x.com", "from": "h@x.com", "encryption": "starttls" } }

POST /api/v1/setup
{ "code": "AB12CD34", "email": "a@b.c", "password": "...",
  "registration_mode": "open",
  "smtp": { "host": "...", "port": 587, "username": "...", "password": "...",
            "from": "...", "encryption": "starttls" } }   // smtp 可省略
→ 201 { "success":true, "data":{"access_token":"...","refresh_token":"...","user":{...}} }
```