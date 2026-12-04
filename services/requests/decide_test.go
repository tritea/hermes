package requests_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/config"
	"git.podcode.net/podcode/hermes/services"
	servicesrequests "git.podcode.net/podcode/hermes/services/requests"
)

func TestApplyDecisionFirstAnswerWins(t *testing.T) {
	h := start(t)
	done, _ := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")
	in := model.DecisionInput{Type: model.DecisionTypeAllow}
	first, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, in, model.DecisionViaWeb)
	require.NoError(t, err)
	assert.Equal(t, model.RequestStatusApproved, first.Status)
	in2 := model.DecisionInput{Type: model.DecisionTypeDeny, Message: strPtr2("later")}
	_, err = h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, in2, model.DecisionViaWeb)
	require.ErrorIs(t, err, servicesrequests.ErrRequestNotPending)
	res := <-done
	assert.Contains(t, requireAllow(t, res), `"behavior":"allow"`)
}

func TestApplyDecisionValidation(t *testing.T) {
	h := start(t)
	done, _ := h.awaitInBackground("sess-1")
	req := h.waitForPending(t, "sess-1")
	bad := []model.DecisionInput{
		{Type: "maybe"},
		{Type: model.DecisionTypeAnswer, Answers: map[string]string{"q": "a"}},
		{Type: model.DecisionTypeDeny, Message: strPtr2(make2001())},
	}
	for _, in := range bad {
		_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, in, model.DecisionViaWeb)
		require.Error(t, err, "%+v", in)
		var svcErr *services.Error
		require.ErrorAs(t, err, &svcErr, "must be a services.Error")
		assert.Equal(t, 400, svcErr.Status)
	}
	in := model.DecisionInput{Type: model.DecisionTypeDeny, Message: strPtr2("try another way")}
	_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, in, model.DecisionViaAPI)
	require.NoError(t, err)
	res := <-done
	assert.Contains(t, requireAllow(t, res), `"message":"try another way"`)
}

func TestApplyDecisionNotFound(t *testing.T) {
	h := start(t)
	_, err := h.Svc.ApplyDecision(context.Background(), "user-b", "req-x",
		model.DecisionInput{Type: model.DecisionTypeAllow}, model.DecisionViaWeb)
	var svcErr *services.Error
	require.ErrorAs(t, err, &svcErr)
	assert.Equal(t, 404, svcErr.Status)
	assert.Equal(t, model.CodeNotFound, svcErr.Code)
}

func TestHoldCeilings(t *testing.T) {
	t.Run("perToken", func(t *testing.T) {
		h := start(t, func(c *config.Config) { c.Hooks.MaxHoldsPerToken = 2 })
		dones := make([]chan servicesrequests.AwaitResult, 2)
		for i := range dones {
			dones[i], _ = h.awaitInBackground("sess-a")
		}
		require.Eventually(t, func() bool {
			var n int64
			require.NoError(t, h.DB.Model(&model.Request{}).
				Where("status = ?", model.RequestStatusPending).Count(&n).Error)
			return n == 2
		}, 2*time.Second, 5*time.Millisecond)
		done3 := make(chan servicesrequests.AwaitResult, 1)
		go func() {
			in := h.awaitInput("sess-a")
			res, err := h.Svc.AwaitPermission(context.Background(), in)
			if err == nil {
				done3 <- res
			}
		}()
		res := <-done3
		assert.Equal(t, model.HookOutcomeShed, res.Outcome)
		assert.Equal(t, `{}`, requireAllow(t, res))
		var count int64
		require.NoError(t, h.DB.Model(&model.Request{}).Where("status = ?", model.RequestStatusPending).Count(&count).Error)
		assert.Equal(t, int64(2), count)
	})
}

func TestHoldCeilingsPerUserAndGlobal(t *testing.T) {
	t.Run("perUser", func(t *testing.T) {
		h := start(t, func(c *config.Config) { c.Hooks.MaxHoldsPerUser = 1 })
		_, cancel1 := h.awaitInBackground("sess-a")
		defer cancel1()
		h.waitForPending(t, "sess-a")
		done2 := make(chan servicesrequests.AwaitResult, 1)
		go func() {
			in := h.awaitInput("sess-b")
			res, err := h.Svc.AwaitPermission(context.Background(), in)
			if err == nil {
				done2 <- res
			}
		}()
		res := <-done2
		assert.Equal(t, model.HookOutcomeShed, res.Outcome)
	})
	t.Run("global", func(t *testing.T) {
		h := start(t, func(c *config.Config) { c.Hooks.MaxHoldsGlobal = 1 })
		_, cancel1 := h.awaitInBackground("sess-a")
		defer cancel1()
		h.waitForPending(t, "sess-a")
		done2 := make(chan servicesrequests.AwaitResult, 1)
		go func() {
			in := h.awaitInput("sess-b")
			in.UserID = "other-user"
			in.APITokenID = "other-token"
			res, err := h.Svc.AwaitPermission(context.Background(), in)
			if err == nil {
				done2 <- res
			}
		}()
		res := <-done2
		assert.Equal(t, model.HookOutcomeShed, res.Outcome)
	})
	t.Run("releaseThenHoldAgain", func(t *testing.T) {
		h := start(t, func(c *config.Config) { c.Hooks.MaxHoldsPerToken = 1 })
		done1, _ := h.awaitInBackground("sess-a")
		req := h.waitForPending(t, "sess-a")
		in := model.DecisionInput{Type: model.DecisionTypeAllow}
		_, err := h.Svc.ApplyDecision(context.Background(), h.UserID, req.ID, in, model.DecisionViaWeb)
		require.NoError(t, err)
		<-done1
		done2, cancel2 := h.awaitInBackground("sess-b")
		defer func() {
			cancel2()
			<-done2
		}()
		h.waitForPending(t, "sess-b")
	})
}

func TestMarkAbandonedOnBoot(t *testing.T) {
	h := start(t)
	now := h.Clock.Now()
	stale := model.Request{
		ID: newID(), UserID: h.UserID, ClaudeSessionID: "sess-old",
		Kind: model.RequestKindPermission, Status: model.RequestStatusPending,
		HookEvent: model.HookEventPermissionRequest,
		WaitUntil: &now, CreatedAt: now,
	}
	require.NoError(t, h.DB.Create(&stale).Error)
	n, err := h.Svc.MarkAbandonedOnBoot(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	var row model.Request
	require.NoError(t, h.DB.Where("id = ?", stale.ID).First(&row).Error)
	assert.Equal(t, model.RequestStatusAbandoned, row.Status)
	assert.Equal(t, model.ResponseStatusNone, row.ResponseStatus)
	require.NotNil(t, row.RespondedAt)
}

func make2001() string { return string(make([]rune, 2001)) }
