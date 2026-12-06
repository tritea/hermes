# P2-01: 请求历史、筛选、导出与统计

**What to build:** 决策过的请求可查可搜可导出：新的"历史"页（状态/类型/工具/接入/时间范围/高风险/决策来源筛选 + 分页 + CSV 导出），统计接口与页面（请求数、决策构成、平均等待、超时率、本地先处理率，按接入/项目/工具/高风险分布，轮次按 Stop 计数近似）。

**Blocked by:** None.

**Status:** ready-for-agent

- [ ] `GET /api/v1/requests` 筛选参数扩展：`status`（pending/done/all，done=全部终态）、`kind`、`tool_name`、`token_id`、`session_id`、`from`/`to`（RFC3339 时间范围）、`risk`（bool：仅高风险）、`decision_via`（web/api/system）、`q`（summary 子串，≤200 字明文匹配，不做正文全文检索）；分页沿用 page/limit；返回 total
- [ ] `GET /api/v1/requests/stats?from=&to=`：总数、决策构成、平均/中位等待时长（created→decided，未决策不计）、超时率、本地先处理率、按接入/项目/工具/高风险的分布、轮次数（近 7 天 Stop 计数近似并注明）；时间范围默认近 7 天
- [ ] `GET /api/v1/requests/export.csv?同筛选参数`：CSV 导出（元数据 + 摘要，不含加密正文）；防公式注入（= + - @ 开头的字段加前导单引号）；Content-Disposition attachment
- [ ] 复合索引迁移 00006（status+created_at、token_id+created_at、session_id+created_at 等按查询形状）
- [ ] 前端：新"历史"页（筛选表单 + 表格 + 导出按钮），统计卡片/表格区；导航加入口；中英双语
- [ ] 正文超保留期（7 天）只剩元数据时，页面如实标注"正文已过期清除"
- [ ] 测试：筛选矩阵、stats 聚合（SQLite+PG 形状一致）、CSV 公式注入防护、属主隔离；`go test -race` 全绿、`npm run test` 全绿