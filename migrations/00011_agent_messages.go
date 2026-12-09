// 版本 11：远程代理通道的消息表（票 01，ADR-0013）。agent_messages 按
// 会话存代理与服务器之间的对话消息：seq 是服务端按会话分配的自增序号，
// (claude_session_id, seq) 唯一约束是重放幂等的最后一道闸；text 记录级
// 加密（密文形态与其他加密列一致，迁移不关心内容）。purpose=agent 的
// Token 复用 api_tokens 表，词汇只增不改，本版本不动它的结构。
// 文件名前缀就是版本号；只向前迁移（ADR-0003）。
package migrations

import (
	"context"
	"database/sql"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(up00011, nil) // down 为 nil：只向前
}

func up00011(ctx context.Context, tx *sql.Tx) error {
	return automigrate(ctx, tx, &s11AgentMessage{})
}
