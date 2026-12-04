package model

import "errors"

// ErrNotFound 表示按属主或业务键查不到资源。仓储把它与 GORM 的
// 记录不存在错误区分开，接口层按场景映射成 404 或等价的稳定错误码。
var ErrNotFound = errors.New("resource not found")

// ErrConflict 表示并发状态冲突：带条件的更新没有命中预期的行。
var ErrConflict = errors.New("state conflict")
