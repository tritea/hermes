// hermes 命令行入口。
//
// @title                      Hermes API
// @version                    v1
// @description                Hermes 把本机 Claude Code 的 Hook 事件接到公网服务上，让用户离开电脑后仍能收到提醒、处理待确认的事项、给正在运行的会话补充指示。
// @description                接口形态与 docs/plan/api.md 一致。所有 /api/v1 响应用统一包络：
// @description                `{"success": true, "data": {}, "error": null, "meta": null}`；
// @description                失败时 `error` 是带 `code` 与 `message` 的对象，`code` 是稳定的机器可读值（api.md 第 2 节）。
// @description                时间一律 RFC3339 的 UTC，ID 是 UUIDv7 字符串。列表接口用 `page` 与 `limit` 翻页，`meta` 里返回 `total`、`page`、`limit`。
// @description                两种凭证都走 `Authorization: Bearer <凭证>`，按前缀区分（api.md 第 3 节）：
// @description                API Token 以 `hermes_` 开头，只能上报 Hook 事件；Access Token 是 JWT，调用除 Hook 接收接口之外的全部接口。
//
// @securityDefinitions.apikey BearerAuth
// @in                         header
// @name                       Authorization
// @description                登录后拿到的 Access Token（JWT）。请求头形态：`Authorization: Bearer <access_token>`。
// @description                Swagger 2.0 用 apiKey 表达 Bearer 头；客户端按 api.md 第 3 节传凭证。
package main

import "git.podcode.net/podcode/hermes/cmd"

func main() {
	cmd.Execute()
}
