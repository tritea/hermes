// 连接注册表（票 01、ADR-0013）：按 token 记录在线代理，提供在线查询与
// 下发通道；连接关闭时触发下线回调。同一 token 的新连接替换旧连接
// （代理重启重连的场景），旧连接被就地关闭——一条凭证一条通道。
package agentserver

import "sync"

// Registry 是按 token 键控的在线代理注册表。
type Registry struct {
	mu      sync.Mutex
	entries map[string]*registryEntry
	// offline 在有连接下线时触发（nil 时忽略）：后续工单用它更新会话
	// 状态（票 02 的“web 显示离线”）。
	offline func(tokenID string)
	// online 在有新连接登记时触发（nil 时忽略）：票 03 用它补投离线期间
	// 排队的决策回执。
	online func(tokenID string)
	// replaced 在同 Token 的新连接替换旧连接时触发（nil 时忽略）：票 27 用
	// 它在重连登记处对账残留 running 行（替换路径不会触发下线回调）。
	replaced func(tokenID string)
}

// newRegistry 构造空注册表。
func newRegistry() *Registry {
	return &Registry{entries: map[string]*registryEntry{}}
}

// registryEntry 是一条在线连接的登记项。
type registryEntry struct {
	send  func(Frame) bool // 下发一帧：投递进队列即成功，满/关则丢弃
	close func()           // 被替换时就地关闭旧连接
	done  <-chan struct{}  // 连接结束信号：替换与移除的比较锚点
}

// SetOfflineHook 登记下线回调（只保留最后一个；nil 清除）。
func (r *Registry) SetOfflineHook(fn func(tokenID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.offline = fn
}

// SetOnlineHook 登记上线回调（只保留最后一个；nil 清除）。
func (r *Registry) SetOnlineHook(fn func(tokenID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.online = fn
}

// SetReplacedHook 登记“旧连接被替换”回调（只保留最后一个；nil 清除）。
func (r *Registry) SetReplacedHook(fn func(tokenID string)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replaced = fn
}

// register 登记一条连接：同 token 已有连接时关闭旧连接（替换语义）。
func (r *Registry) register(tokenID string, entry *registryEntry) {
	r.mu.Lock()
	old := r.entries[tokenID]
	r.entries[tokenID] = entry
	online := r.online
	replaced := r.replaced
	r.mu.Unlock()
	if old != nil && old.done != entry.done {
		// 替换：旧连接就地关闭，它的读循环随即退出并“移除自己”——
		// remove 的比较会把这次移除变成 no-op（done 不同），因此下线回调
		// 不会为旧连接触发；残留 running 的对账由 replaced 回调补上（票 27）。
		old.close()
		if replaced != nil {
			replaced(tokenID)
		}
	}
	// 上线回调在锁外触发（与下线回调同一做法）：flush 会回调 registry.Send。
	if online != nil {
		online(tokenID)
	}
}

// remove 只移除仍是本次连接的登记项（比较锚点是结束信号），防止陈旧
// 连接的退出把替换进来的新连接误删。下线回调在锁外触发，回调引用在锁内取。
func (r *Registry) remove(tokenID string, done <-chan struct{}) {
	r.mu.Lock()
	entry := r.entries[tokenID]
	if entry != nil && entry.done == done {
		delete(r.entries, tokenID)
	} else {
		entry = nil
	}
	offline := r.offline
	r.mu.Unlock()
	if entry != nil && offline != nil {
		offline(tokenID)
	}
}

// Online 报告某个 token 是否有在线代理连接。
func (r *Registry) Online(tokenID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[tokenID] != nil
}

// Send 向在线代理下发一帧：投递进它的出站队列即算成功；队列满或已关闭
// 返回 false。慢消费者不能拖住发布方（WHY：下发的是指令信号，代理收不到
// 会因协议超时重连，丢弃优于阻塞）。
func (r *Registry) Send(tokenID string, frame Frame) bool {
	r.mu.Lock()
	entry := r.entries[tokenID]
	r.mu.Unlock()
	if entry == nil {
		return false
	}
	return entry.send(frame)
}
