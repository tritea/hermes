// 用户事件流域服务的用例：真实仓储 + 事务执行器 + 假时钟，验证
// 序号分配与写入同事务（并发不重不漏）、加入外层事务、唤醒语义与
// Since 的属主隔离与游标过滤。
package userfeed_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/clock"
	"git.podcode.net/podcode/hermes/pkg/database"
	"git.podcode.net/podcode/hermes/pkg/dbtx"
	"git.podcode.net/podcode/hermes/pkg/migrate"
	"git.podcode.net/podcode/hermes/pkg/realtime"
	repository "git.podcode.net/podcode/hermes/repository"
	userfeedrepo "git.podcode.net/podcode/hermes/repository/userfeed"
	"git.podcode.net/podcode/hermes/services/userfeed"
)

// harness 是用户事件流域用例的宿主：真实仓储 + 假时钟 + 真实事务执行器。
type harness struct {
	DB    *gorm.DB
	Clock *clock.Fake
	Svc   *userfeed.Service
	Bus   *realtime.Bus
}

// start 装配服务（起点 2026-01-01）。与生产同一份迁移。
func start(t *testing.T) *harness {
	t.Helper()
	fake := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	db, err := database.OpenSQLite(filepath.Join(t.TempDir(), "userfeed-svc.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	sqlDB, err := db.DB()
	require.NoError(t, err)
	provider, err := migrate.NewProvider("sqlite", sqlDB)
	require.NoError(t, err)
	_, err = migrate.Up(context.Background(), provider)
	require.NoError(t, err)
	bus := realtime.NewBus()
	svc := userfeed.New(userfeed.Config{
		Clock:  fake,
		Tx:     repository.NewTxRunner(db),
		Events: userfeedrepo.NewStore(db),
		Bus:    bus,
	})
	return &harness{DB: db, Clock: fake, Svc: svc, Bus: bus}
}

// mustAppend 断言成功并返回事件。
func mustAppend(t *testing.T, svc *userfeed.Service, userID string, typ model.UserEventType, payload map[string]any) model.UserEvent {
	t.Helper()
	ev, err := svc.Append(context.Background(), userID, typ, "ref-1", payload)
	require.NoError(t, err)
	return ev
}

// TestAppend_SeqIncreasesPerUser: 序号按用户从 1 起严格递增；
// created_at 取注入时钟；payload 为 nil 时存空对象；ref_id 原样保存。
func TestAppend_SeqIncreasesPerUser(t *testing.T) {
	h := start(t)

	ev1 := mustAppend(t, h.Svc, "u1", model.UserEventRequestCreated, nil)
	ev2 := mustAppend(t, h.Svc, "u1", model.UserEventRequestUpdated, map[string]any{"status": "pending"})
	ev3 := mustAppend(t, h.Svc, "u2", model.UserEventNoticeCreated, nil)

	assert.Equal(t, []int64{1, 2, 1}, []int64{ev1.Seq, ev2.Seq, ev3.Seq})
	assert.Equal(t, "u1", ev1.UserID)
	assert.Equal(t, string(model.UserEventRequestCreated), ev1.Type)
	assert.Equal(t, "ref-1", ev1.RefID)
	assert.Equal(t, map[string]any{}, ev1.Payload)
	assert.Equal(t, h.Clock.Now(), ev1.CreatedAt)
	assert.Equal(t, map[string]any{"status": "pending"}, ev2.Payload)
}

// TestAppend_RejectsTypesOutsideVocabulary: 封闭词汇之外的类型直接拒绝。
func TestAppend_RejectsTypesOutsideVocabulary(t *testing.T) {
	h := start(t)
	_, err := h.Svc.Append(context.Background(), "u1", "mood.updated", "ref-1", nil)
	require.Error(t, err)
}

// TestAppend_ConcurrentAppendsNoDupNoGap: 并发上报下序号不重不漏。
func TestAppend_ConcurrentAppendsNoDupNoGap(t *testing.T) {
	h := start(t)
	const writers, perWriter = 8, 2
	var mu sync.Mutex
	seqs := make([]int64, 0, writers*perWriter)
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWriter {
				ev := mustAppend(t, h.Svc, "u1", model.UserEventSessionUpdated, nil)
				mu.Lock()
				seqs = append(seqs, ev.Seq)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	slices.Sort(seqs)
	assert.Equal(t, writers*perWriter, len(seqs))
	for i, seq := range seqs {
		assert.Equal(t, int64(i+1), seq, "并发写入的序号必须从 1 起连续")
	}
}

// TestAppend_JoinsOuterTransaction: 生产方把自己的事务经 context 传播时，
// Append 加入同一事务：外层回滚则事件不落库；提交则一起可见。
func TestAppend_JoinsOuterTransaction(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	// 回滚路径：Append 与其它写入一起被回滚。
	err := dbtx.WithinTx(ctx, h.DB, func(ctx context.Context) error {
		if _, err := h.Svc.Append(ctx, "u1", model.UserEventRequestCreated, "ref-1", nil); err != nil {
			return err
		}
		return errRollback
	})
	require.ErrorIs(t, err, errRollback)
	rows, err := h.Svc.Since(ctx, "u1", 0, 200)
	require.NoError(t, err)
	assert.Empty(t, rows, "外层回滚后事件不得残留")

	// 提交路径：两个 Append 加入同一事务，一起可见。
	require.NoError(t, dbtx.WithinTx(ctx, h.DB, func(ctx context.Context) error {
		if _, err := h.Svc.Append(ctx, "u1", model.UserEventRequestCreated, "ref-1", nil); err != nil {
			return err
		}
		if _, err := h.Svc.Append(ctx, "u1", model.UserEventRequestUpdated, "ref-2", nil); err != nil {
			return err
		}
		return nil
	}))
	rows, err = h.Svc.Since(ctx, "u1", 0, 200)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, []int64{1, 2}, []int64{rows[0].Seq, rows[1].Seq})
}

// errRollback 是让外层事务回滚的哨兵错误。
var errRollback = errors.New("rollback sentinel")

// TestAppend_WakesSubscribersWhenOwnTxCommits: Append 自己开启事务时，
// 提交后立即唤醒等待中的订阅者；加入外层事务时不唤醒（由提交方发布）。
func TestAppend_WakesSubscribersWhenOwnTxCommits(t *testing.T) {
	h := start(t)

	ch, cancel := h.Svc.Subscribe("u1")
	defer cancel()

	mustAppend(t, h.Svc, "u1", model.UserEventRequestCreated, nil)

	select {
	case <-ch:
	default:
		t.Fatal("提交自己的事务后必须唤醒等待中的订阅者")
	}
}

// TestAppend_NoWakeWhenJoiningOuterTx: 加入外层事务时不发唤醒信号，
// 唤醒由提交方在提交后发布（services/userfeed 包注释的协作契约）。
func TestAppend_NoWakeWhenJoiningOuterTx(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	ch, cancel := h.Svc.Subscribe("u1")
	defer cancel()

	require.NoError(t, dbtx.WithinTx(ctx, h.DB, func(ctx context.Context) error {
		_, err := h.Svc.Append(ctx, "u1", model.UserEventRequestCreated, "ref-1", nil)
		return err
	}))

	select {
	case <-ch:
		t.Fatal("加入外层事务时不得自己发唤醒信号，唤醒由提交方发布")
	default:
	}
}

// TestSince_FiltersByOwnerAndCursor: 只返回属主大于游标的事件，
// 按 seq 升序；limit 生效。
func TestSince_FiltersByOwnerAndCursor(t *testing.T) {
	h := start(t)
	ctx := context.Background()

	mustAppend(t, h.Svc, "u1", model.UserEventRequestCreated, nil)
	mustAppend(t, h.Svc, "u1", model.UserEventRequestUpdated, nil)
	mustAppend(t, h.Svc, "u2", model.UserEventNoticeCreated, nil)

	rows, err := h.Svc.Since(ctx, "u1", 0, 200)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, []int64{1, 2}, []int64{rows[0].Seq, rows[1].Seq})

	after, err := h.Svc.Since(ctx, "u1", 1, 200)
	require.NoError(t, err)
	require.Len(t, after, 1)
	assert.Equal(t, int64(2), after[0].Seq)

	others, err := h.Svc.Since(ctx, "u3", 0, 200)
	require.NoError(t, err)
	assert.Empty(t, others)
}

// TestSubscribe_CancelRemovesSubscriber: 取消后不再收到唤醒信号。
func TestSubscribe_CancelRemovesSubscriber(t *testing.T) {
	h := start(t)

	ch, cancel := h.Svc.Subscribe("u1")
	cancel()

	mustAppend(t, h.Svc, "u1", model.UserEventRequestCreated, nil)

	select {
	case <-ch:
		t.Fatal("取消订阅后不得再收到信号")
	default:
	}
}

// TestAppend_PublishesToBusWhenOwnTxCommits: Append 自己提交时往总线发
// 同型事件（pkg/realtime.Event），长轮询与挂起循环的等待方都靠它唤醒。
func TestAppend_PublishesToBusWhenOwnTxCommits(t *testing.T) {
	h := start(t)
	ch, cancel := h.Svc.Subscribe("u1")
	defer cancel()

	mustAppend(t, h.Svc, "u1", model.UserEventRequestUpdated, nil)

	select {
	case <-ch:
	default:
		t.Fatal("提交自己的事务后必须唤醒内置等待者")
	}
}
