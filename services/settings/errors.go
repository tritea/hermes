package settings

import (
	"errors"
	"fmt"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/services"
)

// wrapNotFound 把仓储的 ErrNotFound 映射成 404（api.md 第 2 节）：
// 查不到一律 404，不泄露是否存在。
func wrapNotFound(err error) error {
	if errors.Is(err, model.ErrNotFound) {
		return services.NewError(404, model.CodeNotFound, "资源不存在，或不属于当前用户")
	}
	return fmt.Errorf("settings: %w", err)
}
