// say.go：统一发话（票 73）的路线封闭词汇（只增不改）。Go 常量是唯一
// 事实源，前端 schema（api/conversationSchema.ts）与文档按同一张表对齐：
//
//	web_direct  网页行在线在跑 → message.send 直写网页行
//	web_resume  没在跑/被推断为电脑在跑但没有本机行 → message.send 自动续开
//	inbox       电脑在跑且代理写进收件箱（delivered_via=inbox）
//	queued      值守挂起或收件箱退回 → 建排队指令（一轮结束时送达）
//
// route 是服务器选路后的“事后结果”，不预先承诺立即送达。
package model

const (
	SayRouteWebDirect = "web_direct"
	SayRouteWebResume = "web_resume"
	SayRouteInbox     = "inbox"
	SayRouteQueued    = "queued"
)
