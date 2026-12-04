// Package clock 提供可注入的时钟。
// 等待窗口、通知延迟、追问窗口、长轮询的 wait 一律通过 Clock 取时间，
// 业务代码不得直接调用 time.Now 或 time.NewTimer，否则测试只能真的等。
package clock

import "time"

// Clock 是业务代码用到的时间源：取当前时间，以及一个到点触发的计时器。
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// System 是生产环境的真实时钟，全部取 UTC。
type System struct{}

// NewSystem 返回真实时钟。
func NewSystem() *System { return &System{} }

// Now 返回当前 UTC 时间。
func (*System) Now() time.Time { return time.Now().UTC() }

// After 等价于 time.After。
func (*System) After(d time.Duration) <-chan time.Time { return time.After(d) }
