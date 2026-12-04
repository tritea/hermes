// Package contextx 把请求范围的元数据（客户端地址、浏览器标识）放进
// context：传输层在入口写入一次，服务层只读取，不作为显式参数层层传递。
// 缺失不是错误：取不到就当“未知”，只有依赖 IP 做限流键的地方才需要
// 关注空值（空 IP 共用一个桶键，见限流器的文档）。
package contextx

import "context"

// ctxKey 是未导出的键类型：外部只能经 With*/ getter 存取。
type ctxKey int

const (
	keyIP ctxKey = iota
	keyUserAgent
)

// WithIP 返回带客户端地址的 context。传输层在入口调用一次；
// 服务与仓储不得写入。
func WithIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, keyIP, ip)
}

// IP 取客户端地址；没有就是空串（未知）。
func IP(ctx context.Context) string {
	if v, ok := ctx.Value(keyIP).(string); ok {
		return v
	}
	return ""
}

// WithUserAgent 返回带浏览器标识的 context。
func WithUserAgent(ctx context.Context, userAgent string) context.Context {
	return context.WithValue(ctx, keyUserAgent, userAgent)
}

// UserAgent 取浏览器标识；没有就是空串（未知）。
func UserAgent(ctx context.Context) string {
	if v, ok := ctx.Value(keyUserAgent).(string); ok {
		return v
	}
	return ""
}
