package database

import (
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// OpenPostgres 打开 PostgreSQL。连接串形如
// postgres://user:pass@host:5432/hermes?sslmode=require。
// 池比 SQLite 大一些：远程连接的读写可以并行。
func OpenPostgres(dsn string) (*gorm.DB, error) {
	return open(postgres.Open(dsn), 10)
}
