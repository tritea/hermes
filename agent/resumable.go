// 本地 transcript 扫描（票 05b、ADR-0014）：代理收到 resumable.query 后，
// 在对应白名单目录的本地 Claude transcript 目录里只读元数据（会话键、首条
// 用户消息摘要、创建时间），回报给服务器。正文永远不出本机；单文件读取
// 失败只跳过该文件并记日志。目录编码与 research/cli-capabilities.md 的
// 实测一致：路径里非字母数字一律替换成 '-'。
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// 可续开扫描的上限（票 05b、票 13）：一次最多回报 500 条（票 43 分页后
// 放宽），按创建时间倒序；摘要截断到约 120 字——只够人对照，不构成正文
// 外泄。子树枚举本身另有防炸上限（maxResumableDepth/maxResumableDirs），
// 防止把超大目录树整个走进扫描里。
const (
	// 票 43（spec 决策 50）：分页后帧大小有界，上限只防炸——会话 100→500、
	// 子树目录 200→1000。
	maxResumableSessions  = 500
	resumableSummaryLimit = 120
	// maxResumableDepth/maxResumableDirs 是子树枚举的防炸上限（票 13）：
	// 深度 ≤4、目录总数 ≤1000——node_modules 这类又深又广的树到量即停。
	maxResumableDepth = 4
	maxResumableDirs  = 1000
)

// encodeProjectDir 把 cwd 编码成 ~/.claude/projects 下的目录名：字母数字
// 保留，其余字符（盘符冒号、分隔符、点、空格等）一律换成 '-'。实测：
// e:\Workspace\plugins\automail\hermes-spike → e--Workspace-plugins-automail-hermes-spike。
func encodeProjectDir(cwd string) string {
	var b strings.Builder
	b.Grow(len(cwd))
	for _, r := range cwd {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// transcriptMeta 是扫描一个 transcript 得到的只读元数据。
type transcriptMeta struct {
	Summary   string
	CreatedAt time.Time
}

// transcriptLine 是 jsonl 行的最小视图（transcript 内部格式属于 Claude Code
// 私有状态，只取需要的字段，不依赖其余结构）。
type transcriptLine struct {
	Type string `json:"type"`
	// UUID 是行的身份（票 54）：历史回填的图片占位用行自身 uuid 定位——
	// fork 复制的文件读到的就是自己的键与行，定位天然自洽（票 54 评论 6）。
	UUID      string `json:"uuid"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// parseTranscriptMeta 读一个 transcript 的元数据：created_at 优先首行
// timestamp，缺失/不可解析时回退 fallback（文件 mtime）；summary 取首条
// user 文本消息（content 为字符串或 text 块数组两种形态），按 rune 截断。
// 读到首条用户文本即停止，不把整份 transcript 读进内存。
//
// 票 54：单行超过上限时跳过该行继续找（旧 Scanner 的 4MiB 一超即返，会让
// 一张截图之后的历史摘要整体丢失）；读错误返回（调用方保留已解析到的元
// 数据并记日志，不整体失败——单个坏文件不该拖垮整个可续开列表）。
func parseTranscriptMeta(r io.Reader, fallback time.Time) (transcriptMeta, error) {
	meta := transcriptMeta{CreatedAt: fallback}
	lr := newLineReader(r, transcriptMaxLineBytes)
	const maxLines = 5000
	first := true
	for lines := 0; lines < maxLines; {
		line, info, err := lr.Next()
		if err != nil {
			if err == io.EOF {
				return meta, nil
			}
			return meta, err
		}
		lines++
		text := bytes.TrimSpace(line)
		if len(text) == 0 {
			continue
		}
		if first {
			first = false
			if info.TooLong {
				// 截断的头部不是合法 JSON：走宽松扫描。
				if ts := headTimestamp(line); !ts.IsZero() {
					meta.CreatedAt = ts
				}
			} else if ts := transcriptTimestamp(text); !ts.IsZero() {
				meta.CreatedAt = ts
			}
		}
		if info.TooLong {
			// 超限行：不会是（可读的）首条用户文本，跳过继续。
			continue
		}
		if header := firstUserText(text); header != "" {
			meta.Summary = truncate(header, resumableSummaryLimit)
			break
		}
	}
	return meta, nil
}

// transcriptTimestamp 取一行里的 timestamp（RFC3339）；没有或不可解析返回
// 零值。入参持行字节（票 54 审查：超长行不做 string 转换）。
func transcriptTimestamp(line []byte) time.Time {
	var raw transcriptLine
	if err := json.Unmarshal(line, &raw); err != nil || raw.Timestamp == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw.Timestamp)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// headTimestamp 取超限行头部的 timestamp（票 54）：截断的头部不是合法 JSON，
// 走 headField 的宽松扫描。
func headTimestamp(head []byte) time.Time {
	v, ok := headField(head, "timestamp")
	if !ok {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// firstUserText 取一行 user 事件的首条文本；非 user、tool_result 或空文本
// 返回空串。content 支持纯字符串与 `[{type:"text",text:...}]` 两种形态。
func firstUserText(line []byte) string {
	var raw transcriptLine
	if err := json.Unmarshal(line, &raw); err != nil || raw.Type != "user" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw.Message.Content, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw.Message.Content, &blocks); err == nil {
		parts := make([]string, 0, len(blocks))
		for _, b := range blocks {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, strings.TrimSpace(b.Text))
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// subtreeDirs 枚举 folder 的子树（folder 本身 + 深度 ≤maxDepth 的全部子
// 目录，票 13）：隐藏目录（. 开头）整棵剪掉、符号链接目录不跟进（指向的
// 目录不在白名单语义里）、普通文件不算目录；目录数到 maxDirs 即停（防炸
// 上限，到量后的余树直接放弃）。返回顺序确定（字典序深度优先，folder 排
// 最前）。folder 读不了（不存在/无权限）时只返回 folder 本身——编码目录
// 在 projectsRoot 下查不到自然空手而归，根目录的扫描不受影响。
func subtreeDirs(folder string, maxDepth, maxDirs int) []string {
	out := []string{folder}
	var stop error = nil
	// WHY 包一层闭包记深度与计数：WalkDir 的回调只靠返回值控制剪枝，深度
	// 与到量即停都需要外部状态；stop 哨兵错误让 WalkDir 整体终止。
	err := filepath.WalkDir(folder, func(path string, d fs.DirEntry, err error) error {
		if stop != nil {
			return stop
		}
		if err != nil {
			// 单个条目读不了（权限/竞态删除）：跳过该子树，不整体失败。
			return fs.SkipDir
		}
		if path == folder {
			return nil // 子树根本身不计深度，已在结果里。
		}
		// 隐藏目录（. 开头）：.git、.claude、node_modules 之外的本地噪声
		// 一类，对会话目录没有意义（与 dirlist.go 的 listSubdirs 同一取舍）。
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// 符号链接不跟进（WalkDir 的 IsDir 对目录符号链接为 false，这里
		// 再显式剪一次，防未来 WalkDir 语义变化）。
		if d.Type()&fs.ModeSymlink != 0 {
			return fs.SkipDir
		}
		if !d.IsDir() {
			return nil // 普通文件不进结果，不剪枝（文件所在目录照常下探）。
		}
		// 深度按相对 folder 的层级算：相对路径里的分隔符数 + 1（l1 是 1 层，
		// l1\l2 是 2 层）。超过上限剪掉整个子树。
		rel, relErr := filepath.Rel(folder, path)
		if relErr != nil || strings.Count(rel, string(os.PathSeparator)) >= maxDepth {
			return fs.SkipDir
		}
		if len(out) >= maxDirs {
			stop = fs.SkipAll
			return stop
		}
		out = append(out, path)
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) && !errors.Is(err, fs.SkipDir) {
		// folder 本身读不了（不存在/无权限）：只记日志，返回已收集的
		// （即 folder 本身）—— WalkDir 对不存在的根会返回错误。
		return out
	}
	return out
}

// scanResumables 扫描 folder 子树内全部子目录的本地 transcripts（票 13，
// spec 增补 IV 决策 18）：枚举子树 → 各自编码目录 → 到 projectsRoot 下
// 存在才扫。只读元数据（票 05b 契约不变），单个文件读不了就跳过（记日
// 志）；同一 session_id 去重（保留最新的那条）；按创建时间倒序取前 100
// 条。每条的 Folder 是该 transcript 所在编码目录对应的子目录路径（枚举
// 时已知，反推不需要解析 transcript 内容）。projectsRoot 可注入（测试用
// t.TempDir，绝不读写真实 HOME）。
func scanResumables(projectsRoot, folder string, subtree bool, log *slog.Logger) []agentserver.ResumableSession {
	if log == nil {
		log = slog.Default()
	}
	// 票 43 增补：subtree=false 只看恰好等于 folder 的目录（不走进子树），
	// 供侧边栏按目录懒加载时精确取该目录的会话。
	dirs := []string{folder}
	if subtree {
		dirs = subtreeDirs(folder, maxResumableDepth, maxResumableDirs)
	}
	var items []scannedTranscript
	for _, dir := range dirs {
		// 编码目录存在才扫：绝大多数子目录根本没有本地 claude 会话，
		// 一次 Stat 就跳过，不把 os.ReadDir 的错误当噪声。
		transcripts := filepath.Join(projectsRoot, encodeProjectDir(dir))
		if info, err := os.Stat(transcripts); err != nil || !info.IsDir() {
			continue
		}
		items = append(items, scanTranscriptDir(dir, transcripts, log)...)
	}

	// 时间倒序；同一时刻按会话键倒序，保证输出稳定。去重放在排序之后：
	// 同一 session_id 只保留第一条（最新的），folder 取其所在目录。
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].at.Equal(items[j].at) {
			return items[i].at.After(items[j].at)
		}
		return items[i].item.SessionID > items[j].item.SessionID
	})
	seen := make(map[string]bool, len(items))
	deduped := make([]scannedTranscript, 0, len(items))
	for _, item := range items {
		if seen[item.item.SessionID] {
			continue
		}
		seen[item.item.SessionID] = true
		deduped = append(deduped, item)
	}
	if len(deduped) > maxResumableSessions {
		deduped = deduped[:maxResumableSessions]
	}
	out := make([]agentserver.ResumableSession, 0, len(deduped))
	for _, item := range deduped {
		out = append(out, item.item)
	}
	return out
}

// scannedTranscript 是扫描编码目录得到的一条中间结果：元数据加排序用的
// 创建时刻（package 级类型，scanResumables 与 scanTranscriptDir 共用）。
type scannedTranscript struct {
	item agentserver.ResumableSession
	at   time.Time
}

// scanTranscriptDir 扫一个编码目录下的 *.jsonl（folder 是编码目录对应的
// 本地子目录，进每条结果的 Folder 字段）：只读元数据，坏文件保留已解析
// 元数据不整体失败；sessions-index.json 的低成本展示名照旧认。
func scanTranscriptDir(folder, dir string, log *slog.Logger) []scannedTranscript {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Warn("failed to read claude projects dir", "dir", dir, "err", err)
		}
		return nil
	}
	displayNames := loadDisplayNames(dir, log)

	items := make([]scannedTranscript, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".jsonl") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			log.Warn("skip transcript without file info", "path", path, "err", err)
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			log.Warn("skip unreadable transcript", "path", path, "err", err)
			continue
		}
		meta, metaErr := parseTranscriptMeta(file, info.ModTime().UTC())
		_ = file.Close()
		if metaErr != nil {
			// 不整体失败：坏文件（超长行/读错误）跳过剩余内容，保留已解析到的
			// 元数据（created_at 回退值仍有效），列表照常返回该条目。
			log.Warn("transcript metadata truncated", "path", path, "err", metaErr)
		}

		sessionID := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		createdAt := ""
		if !meta.CreatedAt.IsZero() {
			createdAt = meta.CreatedAt.UTC().Format(time.RFC3339)
		}
		items = append(items, scannedTranscript{
			item: agentserver.ResumableSession{
				SessionID: sessionID,
				Folder:    folder,
				// 票 43：展示名与摘要同一 120 字上限——它来自 sessions-index
				// 的 summary 或整条 firstPrompt，不截断时一帧几十上百 KB。
				DisplayName: truncate(displayNames[sessionID], resumableSummaryLimit),
				Summary:     meta.Summary,
				CreatedAt:   createdAt,
			},
			at: meta.CreatedAt,
		})
	}
	return items
}

// sessions-index.json 的最小视图：低成本的展示名来源（summary 优先生成，
// 没有就用 firstPrompt）。文件不存在或格式变化按“没有展示名”处理——这是
// 可选的增强，不影响可续开列表本身。
type sessionsIndex struct {
	Entries []struct {
		SessionID   string `json:"sessionId"`
		Summary     string `json:"summary"`
		FirstPrompt string `json:"firstPrompt"`
	} `json:"entries"`
}

// loadDisplayNames 读取同目录的 sessions-index.json；坏文件只记日志。
func loadDisplayNames(dir string, log *slog.Logger) map[string]string {
	names := map[string]string{}
	raw, err := os.ReadFile(filepath.Join(dir, "sessions-index.json"))
	if err != nil {
		return names
	}
	var index sessionsIndex
	if err := json.Unmarshal(raw, &index); err != nil {
		log.Warn("failed to parse sessions-index.json", "dir", dir, "err", err)
		return names
	}
	for _, entry := range index.Entries {
		if entry.SessionID == "" {
			continue
		}
		name := entry.Summary
		if name == "" {
			name = entry.FirstPrompt
		}
		if name != "" {
			names[entry.SessionID] = name
		}
	}
	return names
}

// handleResumableQuery 处理 resumable.query：目录必须在本地白名单内（服务器
// 本该已挡；本地再验一次，不满足只记日志丢弃）。扫描放独立 goroutine，
// 不堵读循环（其余指令与保活照常处理）。
func (m *SessionManager) handleResumableQuery(frame agentserver.Frame) {
	if frame.RequestID == "" {
		m.sessionError(frame, "invalid_frame")
		return
	}
	if !m.cwdAllowed(frame.Folder) {
		m.cfg.Log.Warn("resumable query for folder outside whitelist dropped", "folder", frame.Folder)
		return
	}
	subtree := frame.Subtree == nil || *frame.Subtree
	go m.scanAndReport(frame.RequestID, frame.Folder, frame.Offset, frame.Limit, subtree)
}

// scanAndReport 扫描并回报（resumable.report 的 seq 由客户端出站序号机制
// 统一盖章，与 reportState/sendAppend 同一路径）。票 43：扫描返回上限内的
// 全量（最新在前），报告只是请求的那一页——total 是上限内的总数，旧服务器
// 不下发 offset/limit（零值）时回整份。
func (m *SessionManager) scanAndReport(requestID, folder string, offset, limit int, subtree bool) {
	list := scanResumables(m.projectsRoot, folder, subtree, m.cfg.Log)
	total := len(list)
	frameOf := func(items []agentserver.ResumableSession) agentserver.Frame {
		return agentserver.Frame{
			Type:       agentserver.FrameResumableReport,
			RequestID:  requestID,
			Folder:     folder,
			Subtree:    &subtree,
			Offset:     offset,
			Limit:      limit,
			Total:      total,
			Resumables: items,
		}
	}
	page := pageSlice(list, offset, limit)
	if limit <= 0 {
		// 票 43 复核（部署顺序防御）：旧服务器不认识分页——它按 32 KiB 的
		// 默认读上限收帧，未分页的整份报告（上限 500 条）会把连接打成
		// 1009。无分页时仍按字节预算截尾（total 照报扫描总数，新服务器
		// 据此知道还有更多）。
		page = fitReportPrefix(page, frameOf, maxLegacyReportBytes)
	}
	m.SendFrame(frameOf(page))
}

// maxLegacyReportBytes 是未分页回报的序列化字节预算（票 43 复核）：旧服务器
// 的读上限是库默认 32 KiB，留出帧头与 JSON 余量后取 24 KiB——新代理接旧
// 服务器时整份报告不超它，连接不会被打成 1009。
const maxLegacyReportBytes = 24 << 10

// fitReportPrefix 返回 items 的最长前缀，使 frameOf(前缀) 的序列化结果不
// 超过预算（二分查找：帧大小随条数单调增）。单条都放不下时返回空前缀——
// 预算优先（分页后的新服务器会继续翻页）。
func fitReportPrefix[T any](items []T, frameOf func([]T) agentserver.Frame, budget int) []T {
	if len(items) == 0 {
		return items
	}
	size := func(n int) int {
		raw, err := json.Marshal(frameOf(items[:n]))
		if err != nil {
			return budget + 1
		}
		return len(raw)
	}
	if size(len(items)) <= budget {
		return items
	}
	lo, hi := 0, len(items)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if size(mid) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return items[:lo]
}

// pageSlice 取一页（票 43）：offset 越界返回空；limit<=0 = 全部（上限内，
// 兼容旧服务器的“不分页”语义）。
func pageSlice[T any](list []T, offset, limit int) []T {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(list) {
		return []T{}
	}
	rest := list[offset:]
	if limit > 0 && limit < len(rest) {
		return rest[:limit]
	}
	return rest
}

// defaultClaudeProjectsRoot 返回 ~/.claude/projects（生产路径）。
func defaultClaudeProjectsRoot() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".claude", "projects")
	}
	return filepath.Join(home, ".claude", "projects")
}
