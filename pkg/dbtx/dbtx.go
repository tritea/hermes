// Package dbtx 通过 context 传播事务。
// services 不接触 *gorm.DB，需要事务时调用 WithinTx；仓储每次从
// context 取句柄，取不到就用默认连接，事务内外一套仓储代码通吃。
package dbtx

import (
	"context"

	"gorm.io/gorm"
)

type txKey struct{}

// WithinTx 在事务里执行 fn 并把事务放进 context；context 里已有事务时直接加入，
// 不再嵌套开启。fn 返回 nil 则提交，返回错误则回滚。
func WithinTx(ctx context.Context, db *gorm.DB, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return fn(ctx) // 已在事务里：直接加入
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}

// From 返回本次操作该用的句柄：context 里带事务就用事务，否则用默认连接。
// 仓储每次执行语句前都从这里取，不得缓存句柄。
func From(ctx context.Context, db *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return db.WithContext(ctx)
}

// HasTx 报告 context 里是否已带事务。判断“这次写入是否随本次调用提交”
// 用：在别的事务里写入时要等外层提交，提交后才该做的事（如唤醒等待中的
// 长轮询）由提交方负责。
func HasTx(ctx context.Context) bool {
	_, ok := ctx.Value(txKey{}).(*gorm.DB)
	return ok
}
