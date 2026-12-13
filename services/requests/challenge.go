// 挑战与批准证明的内存中转（票 24，security-design §5 B 层）：服务器是信
// 封——代理发来的 permission.request 挑战（方向 2）按请求 ID 暂存给网页
// 验签；网页决策附带的批准证明（方向 1）按请求 ID 暂存给持有调用透传到
// permission.decision 帧。两者都只在内存、只在 pending 窗口内存在，不落
// 库（零迁移），完稿即焚（finishHold / TTL 兜底清理）。
package requests

import (
	"sync"
	"time"

	"git.podcode.net/podcode/hermes/model"
)

// AgentChallenge 是代理对一次 permission.request 的签名挑战（票 24）：
// 网页用配对时留下的 proxy_pubkey 验 proxy_sig，失败即禁用批准按钮。
type AgentChallenge struct {
	ProxyFP     string   `json:"proxy_fp"`
	Risk        string   `json:"risk"`
	RiskReasons []string `json:"risk_reasons,omitempty"`
	ToolUseID   string   `json:"tool_use_id"`
	Nonce       string   `json:"nonce"`
	ExpiresAt   int64    `json:"expires_at"`
	ProxySig    string   `json:"proxy_sig"`
}

// challengeTTL 是挑战与证明的内存驻留上限：pending 窗口最长 540 秒，再
// 加宽限；超期条目在每次存取时惰性清除（防泄漏）。
const challengeTTL = 15 * time.Minute

// challengeEntry 是一条暂存条目（值 + 入驻时刻，TTL 判定用）。
type challengeEntry[T any] struct {
	value  T
	stored time.Time
}

// challengeBox 是泛型的内存暂存盒（挑战与批准证明各一只）。
type challengeBox[T any] struct {
	mu    sync.Mutex
	items map[string]challengeEntry[T]
}

func newChallengeBox[T any]() *challengeBox[T] {
	return &challengeBox[T]{items: map[string]challengeEntry[T]{}}
}

// set 存一条（幂等覆盖）；顺带清除超期条目。
func (b *challengeBox[T]) set(id string, value T, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, e := range b.items {
		if now.Sub(e.stored) > challengeTTL {
			delete(b.items, k)
		}
	}
	b.items[id] = challengeEntry[T]{value: value, stored: now}
}

// take 取走一条（单次有效——批准证明只能透传一次）；不存在返回零值+false。
func (b *challengeBox[T]) take(id string) (T, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var zero T
	e, ok := b.items[id]
	if !ok {
		return zero, false
	}
	delete(b.items, id)
	return e.value, true
}

// peek 读一条（挑战可被网页反复拉取，直到请求终态被 finishHold 清走）。
func (b *challengeBox[T]) peek(id string) (T, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var zero T
	e, ok := b.items[id]
	if !ok {
		return zero, false
	}
	return e.value, true
}

// drop 删一条（幂等）。
func (b *challengeBox[T]) drop(id string) {
	b.mu.Lock()
	delete(b.items, id)
	b.mu.Unlock()
}

// —— 代理挑战（方向 2）：permission.request 带来，网页从详情视图读取 ——

// StoreAgentChallenge 暂存一条挑战（请求创建后调用）。
func (s *Service) StoreAgentChallenge(requestID string, ch AgentChallenge, now time.Time) {
	s.challenges.set(requestID, ch, now)
}

// AgentChallengeOf 读一条挑战（请求仍是 pending 时可反复读）；终态由
// finishHold 清走。
func (s *Service) AgentChallengeOf(requestID string) (AgentChallenge, bool) {
	return s.challenges.peek(requestID)
}

// dropChallenge 清走一条挑战（请求终态）。
func (s *Service) dropChallenge(requestID string) {
	s.challenges.drop(requestID)
}

// —— 批准证明（方向 1）：决策请求体带来，持有调用透传到代理 ——

// StoreApproval 暂存一条批准证明（决策落库前调用——持有调用在转换后的
// 唤醒里读取，先存后转保证可见）。
func (s *Service) StoreApproval(requestID string, proof model.ApprovalProof, now time.Time) {
	s.approvals.set(requestID, proof, now)
}

// takeApproval 取走一条批准证明（单次有效）；缺省返回 nil。
func (s *Service) takeApproval(requestID string) *model.ApprovalProof {
	proof, ok := s.approvals.take(requestID)
	if !ok {
		return nil
	}
	return &proof
}

// —— “本对话内不再询问”（票 28）：决策体带来，持有调用透传到代理 ——

// StoreRememberTool 暂存一条“不再询问”标记（决策落库前调用——持有调用
// 在转换后的唤醒里读取，先存后转保证可见）。
func (s *Service) StoreRememberTool(requestID string, now time.Time) {
	s.rememberTools.set(requestID, true, now)
}

// takeRememberTool 取走一条标记（单次有效）；缺省返回 false。
func (s *Service) takeRememberTool(requestID string) bool {
	value, ok := s.rememberTools.take(requestID)
	return ok && value
}
