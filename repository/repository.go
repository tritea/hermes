// Package repository 是数据访问层（GORM），按领域分子包（repository/user、
// repository/audit…）。仓储只提供带属主条件的方法，不提供按主键直取的
// 通用方法（ADR-0006）；接口定义在使用它们的 services 包里，本包提供实现。
// 依赖规则：只依赖 model 与 pkg，不依赖 services、transports。
package repository

import (
	"context"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/pkg/dbtx"
)

// TxRunner 是事务执行器：services 通过自己的 Transactor 接口注入它，
// 事务经 context 传播给仓储（pkg/dbtx）。
type TxRunner struct {
	db *gorm.DB
}

// NewTxRunner 返回绑定默认连接的事务执行器。
func NewTxRunner(db *gorm.DB) *TxRunner {
	return &TxRunner{db: db}
}

// WithinTx 在事务里执行 fn；context 里已有事务时直接加入。
func (r *TxRunner) WithinTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return dbtx.WithinTx(ctx, r.db, fn)
}
