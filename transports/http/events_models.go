// 事件流接口的 Swagger 响应形态：只服务于文档生成（swag init 读取
// 这里的结构体与 JSON 标签），处理器不引用它们。形状锁在
// events_flow_test.go 的黑盒用例上，防止文档与实际响应漂移。
package http

// StreamEventItem 是 GET /events 回应里的一条事件（api.md 第 9 节）。
type StreamEventItem struct {
	Seq       int64          `json:"seq" example:"3"`
	Type      string         `json:"type" example:"request.created" enums:"request.created,request.updated,notice.created,notice.updated,session.updated,instruction.updated,agent.message,agent.message_rejected,agent.session_rejected,agent.session_ended"`
	RefID     string         `json:"ref_id" example:"0197c1ad-…"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"created_at" example:"2026-01-01T00:00:00Z"`
}

// EventsPage 是 GET /events 回应的 data：事件列表与新游标。
type EventsPage struct {
	Events []StreamEventItem `json:"events"`
	Cursor int64             `json:"cursor" example:"5"`
}
