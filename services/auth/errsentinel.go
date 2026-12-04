package auth

import "errors"

// errNotFound 是吊销路径的内部分支信号：目标行不存在、不属于该属主或并发下
// 已被吊销，统一按 404 回应（api.md 第 1 节）。
var errNotFound = errors.New("login session not found")
