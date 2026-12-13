// 配对的纯转发（票 24，security-design §5 B 层）：网页的配对请求经本包下
// 发 pair.request 并等待 pair.result。服务器是信封——看不到也不存配对码
// （结构上不可能：PairProxy 的入参里没有 code），不参与任何密钥材料；验
// 证明、写设备清单、发设备上报全在代理本机。已配对设备清单（devices.
// report）按 Token 只登记展示，撤销只能在本机执行。
package agentserver

import (
	"context"
	"time"

	"github.com/google/uuid"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// DefaultPairTimeout 是等待代理回 pair.result 的上限（票 24）：本机验证
// 是内存与文件操作，15 秒足够；超时回 504 并清理等待表项。
const DefaultPairTimeout = 15 * time.Second

// PairInput 是一次配对请求的载荷（票 24）：只有设备名、客户端公钥与
// client_proof——配对码绝不出现在服务器侧（security-design §5 B 层）。
type PairInput struct {
	DeviceName   string
	ClientPubKey string
	ClientProof  string
}

// PairResult 是配对成功的回应：设备 ID、代理公钥与代理证明（客户端本地
// 校验 sha256(proxy_pubkey) == proxy_fp 且 proxy_proof 通过才落库）。
type PairResult struct {
	DeviceID    string
	ProxyPubKey string
	ProxyProof  string
}

// PairProxy 发起一次配对（票 24）：校验归属与在线 → 生成 request_id →
// 经注册表下发 pair.request → 等待 pair.result（上限 15s）。代理回
// ok=false 时按其 error 词汇回 409（pair_unavailable / invalid_pair_proof /
// pair_locked），让前端能区分“电脑上没有有效配对码”与“证明不通过”。
func (s *Service) PairProxy(ctx context.Context, userID, agentID string, in PairInput) (PairResult, error) {
	tok, err := s.agentToken(ctx, userID, agentID)
	if err != nil {
		return PairResult{}, err
	}
	if !s.registry.Online(tok.ID) {
		return PairResult{}, offlineErr()
	}
	requestID := uuid.NewString()
	wait := make(chan Frame, 1)
	s.pairMu.Lock()
	s.pendingPair[requestID] = wait
	s.pairMu.Unlock()
	defer s.clearPendingPair(requestID)
	if !s.registry.Send(tok.ID, Frame{
		Type:         FramePairRequest,
		RequestID:    requestID,
		DeviceName:   in.DeviceName,
		ClientPubKey: in.ClientPubKey,
		ClientProof:  in.ClientProof,
	}) {
		return PairResult{}, offlineErr()
	}
	timer := time.NewTimer(s.pairTimeout)
	defer timer.Stop()
	select {
	case frame := <-wait:
		if !frame.PairOK {
			return PairResult{}, services.NewError(409, model.CodeConflict, pairFailMessage(frame.Error))
		}
		return PairResult{DeviceID: frame.DeviceID, ProxyPubKey: frame.ProxyPubKey, ProxyProof: frame.ProxyProof}, nil
	case <-timer.C:
		return PairResult{}, services.NewError(504, model.CodeAgentOffline, "助手未响应配对请求")
	case <-ctx.Done():
		return PairResult{}, ctx.Err()
	}
}

// pairFailMessage 折代理回执的错误词汇为面向用户的文案（票 24 封闭词汇）。
func pairFailMessage(code string) string {
	switch code {
	case "invalid_pair_proof":
		return "配对码或校验值不正确，请在电脑上重新生成配对串"
	case "pair_locked":
		return "错误次数过多，配对已锁定；请在电脑上重新生成配对串"
	default:
		return "电脑上没有有效的配对码，请先运行 hermes-agent --pair"
	}
}

// ListProxyDevices 取某代理最近一次上报的已配对设备清单（票 24）：只读
// 展示，撤销只能在本机（--revoke-device）执行。未上报返回空切片。
func (s *Service) ListProxyDevices(ctx context.Context, userID, agentID string) ([]PairedDeviceView, error) {
	tok, err := s.agentToken(ctx, userID, agentID)
	if err != nil {
		return nil, err
	}
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	rows := s.deviceReports[tok.ID]
	if rows == nil {
		return []PairedDeviceView{}, nil
	}
	out := make([]PairedDeviceView, len(rows))
	copy(out, rows)
	return out, nil
}

// handlePairResult 处理 pair.result（票 24）：按 request_id 投递给等待中
// 的 HTTP 请求；迟到/未知回执只记日志丢弃，水位照常推进（与其他回报帧
// 同一语义——不推进会让后续帧被严格 seq 门永久吞掉）。
func (s *Service) handlePairResult(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil
	}
	if frame.RequestID == "" {
		return s.invalidFrame(frame)
	}
	*watermark = frame.Seq
	s.pairMu.Lock()
	wait, ok := s.pendingPair[frame.RequestID]
	if ok {
		delete(s.pendingPair, frame.RequestID)
	}
	s.pairMu.Unlock()
	if !ok {
		s.log.Warn("pair result for unknown request dropped", "token_id", tok.ID, "request_id", frame.RequestID)
		return nil
	}
	// 复制回执字段：帧解码后的结构归读循环所有。
	owned := frame
	select {
	case wait <- owned:
	default:
	}
	return nil
}

// handleDevicesReport 处理 devices.report（票 24）：按 Token 登记最新清
// 单（连接级生命周期，下线清除）；网页只读展示。seq 门与水位语义与其他
// 上报帧一致。
func (s *Service) handleDevicesReport(tok model.APIToken, frame Frame, watermark *int64) *Frame {
	if frame.Seq != *watermark+1 {
		return nil
	}
	*watermark = frame.Seq
	rows := make([]PairedDeviceView, 0, len(frame.Devices))
	rows = append(rows, frame.Devices...)
	s.deviceMu.Lock()
	s.deviceReports[tok.ID] = rows
	s.deviceMu.Unlock()
	return nil
}

// clearDeviceReports 清一个 Token 的设备登记（下线回调触发）。
func (s *Service) clearDeviceReports(tokenID string) {
	s.deviceMu.Lock()
	delete(s.deviceReports, tokenID)
	s.deviceMu.Unlock()
}

// clearPendingPair 删除配对等待表项（超时/断开/投递三路都清理，防泄漏）。
func (s *Service) clearPendingPair(requestID string) {
	s.pairMu.Lock()
	delete(s.pendingPair, requestID)
	s.pairMu.Unlock()
}
