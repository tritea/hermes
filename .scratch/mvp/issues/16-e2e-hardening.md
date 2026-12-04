# 16: 端到端加固

**What to build:** 收尾：安全响应头与严格 CSP；全站不渲染 HTML；日志脱敏复查；PostgreSQL 上跑全量测试套；`hermes migrate` 与启动校验在两种数据库下一致；部署说明（Traefik 超时要求、密钥准备、迁移步骤）；PRD 验收流程 AC-1 到 AC-7 逐条过一遍。

**Blocked by:** 15（已完成的加密清理是其前置）。**可与 14 并行的部分**：部署说明、CSP 响应头与安全头中间件、日志脱敏复查、票 11 偶发测试加固、票 07 的 response_status 空值清理——这些不依赖 14。**必须等 14 完成的部分**：PostgreSQL 全量回归、AC-1 到 AC-7 验收清单、删除原型目录（要等最后一张动代码的票落定，避免回归跑在半截树上）。

**Status:** 主体已完成并验收（安全头、去抖、response_status 修复、deploy.md、原型已删）。剩余尾部：PostgreSQL 全量回归（本机无 PG 实例，5432 不可达；要么本机装 PG/起容器后跑，要么留给用户在其部署环境跑 `HERMES_TEST_PG_DSN=... go test -race ./...`）、AC-1 到 AC-7 验收清单、最终全树验证。

- [ ] 安全头中间件（CSP、X-Content-Type-Options 等）与 `tech-doc.md` 4.1 一致；`gosec` 无新增高危
- [ ] `HERMES_TEST_PG_DSN` 设好后全量测试在 PostgreSQL 通过，未设置时明确跳过并说明
- [ ] PostgreSQL 下迁移、启动校验、hook 全链路、决策、长轮询各跑一遍冒烟
- [ ] 日志无敏感字段复查（对全部 handler 触发一遍后断言日志内容）
- [ ] 部署说明：入口读超时必须大于最长挂起时间（等待窗口加 30 秒余量）、禁止 CDN、密钥清单、迁移与滚动发布顺序
- [ ] AC-1 到 AC-7 全部勾选；覆盖率不低于 80%；`go vet`、`staticcheck`、前端类型检查全绿
- [ ] 删除 `.scratch/spike/`（结论已并入 FINDINGS.md 与文档），`.scratch/mvp/` 保留
