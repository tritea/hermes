// Package reencrypt 是密钥轮换的批量重加密维护命令的数据访问层
// （system-design 第 4 节：轮换密钥 = 增加新密钥并激活，旧数据读到时可以
// 再加密，或者由维护命令批量处理）。
// 按 id 游标分块推进：只重写密文编号不等于激活编号的行，跑一半失败重跑
// 也安全（已在新编号上的行按编号跳过，不重复解密）。
package reencrypt

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"git.podcode.net/podcode/hermes/model"
	"git.podcode.net/podcode/hermes/pkg/crypto"
	"git.podcode.net/podcode/hermes/repository/codec"
)

// column 是一张表里一个加密列的重加密目标：表与字段名是 AAD 分量，
// 与写入路径的约定一字不差。
type column struct {
	table string // AAD：表名
	field string // AAD：字段名
	model any    // gorm 模型（取表名）
	idCol string // 记录 ID 列名
	owner string // 属主列名（AAD 分量）
	data  string // 密文列名
}

// targets 是全部加密列。新增加密列时在这里登记，轮换命令自动覆盖它。
var targets = []column{
	{table: codec.TableRequests, field: codec.FieldContent, model: model.Request{}, idCol: "id", owner: "user_id", data: "content"},
	{table: codec.TableRequests, field: codec.FieldDecisionMessage, model: model.Request{}, idCol: "id", owner: "user_id", data: "decision_message"},
	{table: codec.TableRequests, field: codec.FieldAnswers, model: model.Request{}, idCol: "id", owner: "user_id", data: "answers"},
	{table: codec.TableInstructions, field: codec.FieldBody, model: model.Instruction{}, idCol: "id", owner: "user_id", data: "body"},
	{table: codec.TableNotices, field: codec.FieldBody, model: model.Notice{}, idCol: "id", owner: "user_id", data: "body"},
	// user_settings 的主键就是 user_id：记录 ID 与属主同一列（票 P2-04）。
	{table: codec.TableUserSettings, field: codec.FieldRejectTemplates, model: model.UserSettings{}, idCol: "user_id", owner: "user_id", data: "reject_templates"},
	{table: codec.TableUserSettings, field: codec.FieldInstructionTemplates, model: model.UserSettings{}, idCol: "user_id", owner: "user_id", data: "instruction_templates"},
}

// Stats 是一次批量重加密的结果：各列扫描与重写的行数。
type Stats struct {
	// Scanned 是带密文（列非 NULL）被读过的行数，含已在新编号上的。
	Scanned int64
	// Reencrypted 是实际重写过的行数：编号不同于激活编号的。
	Reencrypted int64
	// PerColumn 是各列的重写行数，键为表.字段。
	PerColumn map[string]int64
}

// Store 是批量重加密的仓储。db 是默认连接：维护命令不走请求事务。
type Store struct {
	db *gorm.DB
}

// NewStore 返回仓储实现。
func NewStore(db *gorm.DB) *Store {
	return &Store{db: db}
}

// Run 把全部加密列重加密到 codec 的激活编号。chunk 是每批扫描的行数，
// 非正值按 500 处理。任一行解不开（密钥缺失、AAD 不匹配）就整体失败
// 返回错误——不带病重写；错误信息带表与行 ID，已重写的行留在原地，
// 重跑从游标之后继续，不会重复劳动也不会半行半行地写。
func (s *Store) Run(ctx context.Context, c *codec.Codec, chunk int) (*Stats, error) {
	if chunk <= 0 {
		chunk = 500
	}
	stats := &Stats{PerColumn: map[string]int64{}}
	active := c.ActiveKeyID()
	for _, col := range targets {
		reencrypted, scanned, err := s.runColumn(ctx, c, active, col, chunk, stats)
		if err != nil {
			return nil, err
		}
		key := col.table + "." + col.field
		stats.PerColumn[key] = reencrypted
		stats.Scanned += scanned
		stats.Reencrypted += reencrypted
	}
	return stats, nil
}

// runColumn 用 id 游标分块处理一列：SELECT 一批 → 按编号挑出旧密文 →
// 解密 → 重加密 → 逐行 UPDATE。游标只前进，行数少于一批就收尾。
func (s *Store) runColumn(ctx context.Context, c *codec.Codec, active string, col column, chunk int, stats *Stats) (reencrypted int64, scanned int64, err error) {
	lastID := ""
	for {
		if err := ctx.Err(); err != nil {
			return 0, 0, fmt.Errorf("reencrypt canceled: %w", err)
		}
		var batch []rowKey
		q := s.db.Table(col.table).
			Where(fmt.Sprintf("%s > ?", col.idCol), lastID).
			Order(col.idCol + " ASC").
			Limit(chunk).
			Select(fmt.Sprintf("%s AS record_id, %s AS owner_id, %s AS blob", col.idCol, col.owner, col.data))
		if err := q.Scan(&batch).Error; err != nil {
			return 0, 0, fmt.Errorf("failed to scan %s: %w", col.table, err)
		}
		if len(batch) == 0 {
			return reencrypted, scanned, nil
		}
		for _, r := range batch {
			lastID = r.RecordID
			if len(r.Blob) == 0 {
				continue // NULL：没有要轮换的密文
			}
			scanned++
			keyID, err := crypto.RecordKeyID(r.Blob)
			if err != nil {
				return 0, 0, fmt.Errorf("%s.%s 行 %s 的密文布局无法解析: %w", col.table, col.data, r.RecordID, err)
			}
			if keyID == active {
				continue // 已在激活编号上：resumable，跳过
			}
			pt, err := c.Open(col.table, col.field, r.RecordID, r.OwnerID, r.Blob)
			if err != nil {
				return 0, 0, fmt.Errorf("%s.%s 行 %s 解密失败: %w", col.table, col.data, r.RecordID, err)
			}
			fresh, err := c.Seal(col.table, col.field, r.RecordID, r.OwnerID, pt)
			// 明文用完即弃：重加密完立刻覆盖变量，尽快交给 GC。
			pt = nil
			if err != nil {
				return 0, 0, fmt.Errorf("%s.%s 行 %s 重加密失败: %w", col.table, col.data, r.RecordID, err)
			}
			res := s.db.Table(col.table).
				Where(fmt.Sprintf("%s = ?", col.idCol), r.RecordID).
				Update(col.data, fresh)
			if res.Error != nil {
				return 0, 0, fmt.Errorf("failed to update %s.%s 行 %s: %w", col.table, col.data, r.RecordID, res.Error)
			}
			reencrypted++
		}
		if len(batch) < chunk {
			return reencrypted, scanned, nil
		}
	}
}

// rowKey 是一批扫描里的最小行投影。
type rowKey struct {
	RecordID string
	OwnerID  string
	Blob     []byte
}
