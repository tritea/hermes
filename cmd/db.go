// 命令行共用的数据库小工具。
package cmd

import (
	"gorm.io/gorm"
)

// closeGorm 关闭 gorm 背后的连接池（*gorm.DB 本身没有 Close）。
func closeGorm(db *gorm.DB) error {
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
