package database

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// OpenSQLite 打开（必要时创建）SQLite 数据库文件。
// WAL + busy_timeout：读写不互斥、写锁短暂冲突时忙等待，避免并发写入立即报忙；
// foreign_keys：库里有外键时启用强制；
// secure_delete：删除时覆盖内容，到期删除的要求落到存储层；
// _txlock=immediate：事务一开始就拿写锁并受 busy_timeout 保护，
// 避免 WAL 下“先读后写”升级锁时立即失败。
func OpenSQLite(path string) (*gorm.DB, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("failed to create data directory %s: %w", dir, err)
		}
	}
	dsn := "file:" + path +
		"?_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=secure_delete(1)" +
		"&_txlock=immediate"
	return open(sqlite.Open(dsn), 4)
}
