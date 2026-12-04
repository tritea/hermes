# 01: 工程骨架与迁移

**What to build:** `hermes serve` 能启动一个 HTTP 服务：`/healthz` 返回 200，`/readyz` 在数据库可达且迁移是最新的返回 200，否则 503；`hermes migrate` 执行 goose 迁移；有未执行的迁移时 `serve` 拒绝启动并提示执行迁移命令；前端工程能 `npm run build`，构建产物嵌入二进制，浏览器打开根路径能看到页面。测试用黑盒缝从命令行入口一路打到健康检查。

**Blocked by:** None (can start immediately).

**Status:** ready-for-agent

- [ ] 目录结构符合 `docs/plan/architecture.md` 第 3 节，依赖规则第 4 节成立（`go vet` 通过，`services` 不接触 `*gorm.DB`）
- [ ] `model`、`repository`、`services`、`transports`、`pkg`、`internal/app`、`internal/testkit` 各就各位
- [ ] 迁移 0001 建立全部 v1 表（按 `system-design.md` 1.1–1.3），SQLite 与 PostgreSQL 都能跑
- [ ] 有未执行的迁移时 `serve` 退出码非 0，错误信息给出迁移命令
- [ ] `internal/testkit` 能起一个真实路由加临时 SQLite 的测试服务，黑盒测试覆盖健康检查
- [ ] `go test -race ./...` 全绿；Go 包覆盖率不低于 80%
- [ ] `npm run build` 产物嵌入二进制；根路径返回页面，未匹配的 `/api/*` 路径返回 JSON 404
- [ ] 配置缺 `database.driver` 等必填项时启动报错退出
