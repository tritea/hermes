package contextx_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"git.podcode.net/podcode/hermes/pkg/contextx"
)

func TestContextx_MissingValuesAreEmpty(t *testing.T) {
	ctx := context.Background()
	assert.Empty(t, contextx.IP(ctx), "缺失不是错误：取不到就是未知")
	assert.Empty(t, contextx.UserAgent(ctx))
}

func TestContextx_SetOnceAndRead(t *testing.T) {
	ctx := contextx.WithUserAgent(contextx.WithIP(context.Background(), "203.0.113.9"), "UA/1")
	assert.Equal(t, "203.0.113.9", contextx.IP(ctx))
	assert.Equal(t, "UA/1", contextx.UserAgent(ctx))

	// 派生 context 保留值；其它值不受影响。
	assert.Empty(t, contextx.IP(contextx.WithUserAgent(context.Background(), "UA/2")))
}
