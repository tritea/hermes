package token

import (
	"context"
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// PolicyInput 是一次值守策略的部分更新（api.md 第 6 节 PATCH /tokens/{id}）：
// 非 nil 字段生效。EventPolicy 是整个接入映射的替换值，缺省键视为接入。
type PolicyInput struct {
	WatchMode       *bool
	EventPolicy     *map[string]bool
	StopHoldSeconds *int
}

// UpdatePolicy 部分更新属主一条 Token 的值守策略，返回更新后的 Token
// 视图（不含明文）。修改立即生效：hook 处理链路每次上报都读 Token 行。
// 目标不存在或不属于当前用户都按 404 回应（api.md 第 1 节）。
func (s *Service) UpdatePolicy(ctx context.Context, userID, tokenID string, in PolicyInput) (model.APIToken, error) {
	if _, err := s.tokens.GetAPITokenByID(ctx, userID, tokenID); err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.APIToken{}, services.NewError(404, model.CodeNotFound, "Token 不存在，或不属于当前用户")
		}
		return model.APIToken{}, fmt.Errorf("failed to load api token: %w", err)
	}
	patch, issues := buildPolicyPatch(in)
	if len(issues) > 0 {
		return model.APIToken{}, services.ValidationError(issues)
	}
	if patch.WatchMode == nil && patch.EventPolicy == nil && patch.StopHoldSeconds == nil {
		return model.APIToken{}, services.ValidationError([]model.FieldIssue{{Field: "policy", Rule: "required"}})
	}
	row, err := s.tokens.UpdateAPITokenPolicy(ctx, userID, tokenID, patch)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return model.APIToken{}, services.NewError(404, model.CodeNotFound, "Token 不存在，或不属于当前用户")
		}
		return model.APIToken{}, fmt.Errorf("failed to update api token policy: %w", err)
	}
	return *row, nil
}

// resolveCreatePolicy 把创建输入收敛成落库值并逐项校验：挂起时长超范围、
// 事件键未知都报字段问题；未给出的策略取默认值（false / 全部接入 / 60）。
func resolveCreatePolicy(in CreateInput) (bool, string, int, []model.FieldIssue) {
	watchMode := false
	if in.WatchMode != nil {
		watchMode = *in.WatchMode
	}
	holdSeconds := model.APITokenStopHoldDefaultSeconds
	var issues []model.FieldIssue
	if in.StopHoldSeconds != nil {
		if *in.StopHoldSeconds < model.APITokenStopHoldMinSeconds ||
			*in.StopHoldSeconds > model.APITokenStopHoldMaxSeconds {
			issues = append(issues, model.FieldIssue{Field: "stop_hold_seconds", Rule: "range"})
		} else {
			holdSeconds = *in.StopHoldSeconds
		}
	}
	issues = append(issues, model.ValidateAPITokenEventPolicy(in.EventPolicy)...)
	policyJSON, err := model.MarshalAPITokenEventPolicy(in.EventPolicy)
	if err != nil {
		issues = append(issues, model.FieldIssue{Field: "event_policy", Rule: "invalid"})
	}
	return watchMode, policyJSON, holdSeconds, issues
}

// buildPolicyPatch 把部分更新收敛成仓储 patch 并逐项校验：挂起时长范围、
// 事件键封闭集合。合法但没有任何字段时由调用方按空 patch 拒绝。
func buildPolicyPatch(in PolicyInput) (model.APITokenPolicyPatch, []model.FieldIssue) {
	var patch model.APITokenPolicyPatch
	var issues []model.FieldIssue
	if in.StopHoldSeconds != nil {
		if *in.StopHoldSeconds < model.APITokenStopHoldMinSeconds ||
			*in.StopHoldSeconds > model.APITokenStopHoldMaxSeconds {
			issues = append(issues, model.FieldIssue{Field: "stop_hold_seconds", Rule: "range"})
		} else {
			patch.StopHoldSeconds = in.StopHoldSeconds
		}
	}
	if in.EventPolicy != nil {
		if policyIssues := model.ValidateAPITokenEventPolicy(*in.EventPolicy); len(policyIssues) > 0 {
			issues = append(issues, policyIssues...)
		} else {
			raw, err := model.MarshalAPITokenEventPolicy(*in.EventPolicy)
			if err != nil {
				issues = append(issues, model.FieldIssue{Field: "event_policy", Rule: "invalid"})
			} else {
				patch.EventPolicy = &raw
			}
		}
	}
	if in.WatchMode != nil {
		patch.WatchMode = in.WatchMode
	}
	return patch, issues
}
