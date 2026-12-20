package apitoken_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"git.podcode.net/podcode/hermes/model"
)

// TestPublicIDOf 票 68：按属主与 Token 行 ID 取 public_id；别的属主与不存在
// 的行返回 ErrNotFound。
func TestPublicIDOf(t *testing.T) {
	ctx := context.Background()
	_, store := openStore(t)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	seedToken(t, store, "t1", "u1", "pub-one", now)

	got, err := store.PublicIDOf(ctx, "u1", "t1")
	require.NoError(t, err)
	assert.Equal(t, "pub-one", got)

	_, err = store.PublicIDOf(ctx, "u2", "t1")
	assert.ErrorIs(t, err, model.ErrNotFound, "别的属主看不到")

	_, err = store.PublicIDOf(ctx, "u1", "missing")
	assert.ErrorIs(t, err, model.ErrNotFound)
}
