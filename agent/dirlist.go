// 白名单根下子目录的列举（票 12，spec 增补 III 决策 17）：代理收到
// dir.list 后，只列举本地白名单根（folder 必须恰好是根之一，服务器本该
// 已挡）的直属子目录——一层；更深的层次由前端逐层展开再查。目录名排序；
// 大小写/分隔符漂移由 SameDir 归一（UnderWhitelist 在每个校验点先 Clean
// 两侧），子目录 path 用 filepath.Join 拼接（前端直接用作会话 cwd）。
package main

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// handleDirList 处理 dir.list：folder 必须恰好是本地白名单根之一（服务
// 器本该已挡；本地再验一次，不满足只记日志丢弃）。列举放独立 goroutine，
// 不堵读循环（与 resumable.query 同一手法）。
func (m *SessionManager) handleDirList(frame agentserver.Frame) {
	if frame.RequestID == "" {
		m.sessionError(frame, "invalid_frame")
		return
	}
	if !m.isLocalRoot(frame.Folder) {
		// 列举的语义就是“根下第一层”：非根目录（根的子目录/白名单外）
		// 记日志丢弃，不回报也不回错误帧——服务器本该已挡。
		m.cfg.Log.Warn("dir list for folder outside local whitelist roots dropped", "folder", frame.Folder)
		return
	}
	go m.listAndReport(frame.RequestID, frame.Folder, frame.Offset, frame.Limit)
}

// isLocalRoot 报告 folder 是否恰好是本地白名单根之一（精确根匹配，沿用
// SameDir 的平台语义）。子树放行（cwdAllowed）与根判定（这里）是两个不同
// 的上界：子树内的目录可以 spawn，但只有根能被列举。
func (m *SessionManager) isLocalRoot(folder string) bool {
	for _, f := range m.cfg.Folders {
		if agentserver.SameDir(folder, f) {
			return true
		}
	}
	return false
}

// listAndReport 列举并回报（dir.report 的 seq 由客户端出站序号机制统一
// 盖章，与 reportState/sendAppend 同一路径）。票 43：报告只是请求的那一页
// ——total 是全部直属子目录数，旧服务器不下发 offset/limit 时回整份。
func (m *SessionManager) listAndReport(requestID, folder string, offset, limit int) {
	dirs := listSubdirs(folder, m.cfg.Log)
	total := len(dirs)
	frameOf := func(items []agentserver.DirEntry) agentserver.Frame {
		return agentserver.Frame{
			Type:      agentserver.FrameDirReport,
			RequestID: requestID,
			Folder:    folder,
			Offset:    offset,
			Limit:     limit,
			Total:     total,
			Dirs:      items,
		}
	}
	page := pageSlice(dirs, offset, limit)
	if limit <= 0 {
		// 票 43 复核：旧服务器按 32 KiB 默认读上限收帧——未分页的整份回报
		// 同样按字节预算截尾（total 照报全部直属子目录数）。
		page = fitReportPrefix(page, frameOf, maxLegacyReportBytes)
	}
	m.SendFrame(frameOf(page))
}

// listSubdirs 列举 folder 的直属子目录（一层）：隐藏目录（. 开头）与
// 读不了的条目跳过（记日志），按目录名排序——前端下拉的顺序稳定。单个
// 条目出错不整体失败；目录读不了返回空列表（记日志）。
func listSubdirs(folder string, log *slog.Logger) []agentserver.DirEntry {
	if log == nil {
		log = slog.Default()
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Warn("failed to read folder for dir list", "folder", folder, "err", err)
		}
		return []agentserver.DirEntry{}
	}
	out := make([]agentserver.DirEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		// 隐藏目录（. 开头）：.git、.claude 之类对会话目录没有意义。
		if strings.HasPrefix(name, ".") {
			continue
		}
		// 非目录条目（文件、符号链接）不列：符号链接指向的目录不在本地
		// 白名单语义里，跟进去会越界。
		if !entry.IsDir() {
			continue
		}
		// 条目元信息读不了（Windows 上偶发的系统目录）：跳过不整体失败。
		if _, err := entry.Info(); err != nil {
			log.Warn("skip subdir without file info", "folder", folder, "name", name, "err", err)
			continue
		}
		out = append(out, agentserver.DirEntry{Name: name, Path: filepath.Join(folder, name)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
