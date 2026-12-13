// “本对话内不再询问”（票 28）：用户在审批卡上明确放行某个工具后，代理在
// **本次远程会话进程存活期间**记住它——之后同类调用不再弹审批，对话结束
// （进程退出）或代理重启即自动失效。集合只在内存里，绝不落盘：审批记忆
// 的语义是“这一场对话”，不是永久放行（永久规则属于本机 Claude Code 的
// 允许规则，由用户在电脑上自己维护）。
package main

import "sync"

// rememberStore 是按会话行键控的已放行工具集合（并发安全）。
type rememberStore struct {
	mu    sync.Mutex
	tools map[string]map[string]bool
}

// newRememberStore 构造空的已放行集合。
func newRememberStore() *rememberStore {
	return &rememberStore{tools: map[string]map[string]bool{}}
}

// add 把工具名加入某会话的已放行集合（幂等）。
func (r *rememberStore) add(sessionRowID, toolName string) {
	if r == nil || sessionRowID == "" || toolName == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	byTool := r.tools[sessionRowID]
	if byTool == nil {
		byTool = map[string]bool{}
		r.tools[sessionRowID] = byTool
	}
	byTool[toolName] = true
}

// has 报告某会话是否已放行该工具。
func (r *rememberStore) has(sessionRowID, toolName string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tools[sessionRowID][toolName]
}

// clear 清空某会话的全部放行记忆（进程退出时调用——对话结束自动失效）。
func (r *rememberStore) clear(sessionRowID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.tools, sessionRowID)
}
