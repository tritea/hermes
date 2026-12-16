// 目录索引（票 43 增补）：会话页侧边栏按目录分组的懒加载需要“哪些目录
// 有本地会话、各有多少”。代理收到 folders.query 后遍历本地全部白名单根
// （与可续开扫描同一套子树枚举与上限），对每个目录只读列举
// ~/.claude/projects/<encodeProjectDir(dir)> 下的 *.jsonl 文件名计数——从
// 不打开文件内容。没有会话的目录不上报；结果按路径排序。
package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	agentserver "git.podcode.net/podcode/hermes/services/agentserver"
)

// handleFoldersQuery 处理 folders.query：列举放独立 goroutine，不堵读循环
// （与 resumable.query / dir.list 同一手法）。本地白名单根是唯一权威——
// 查询帧不带目录，服务器只校验代理归属与在线。
func (m *SessionManager) handleFoldersQuery(frame agentserver.Frame) {
	if frame.RequestID == "" {
		m.sessionError(frame, "invalid_frame")
		return
	}
	go m.scanFoldersAndReport(frame.RequestID)
}

// scanFoldersAndReport 扫描并回报目录索引（folders.report 的 seq 由客户端
// 出站序号机制统一盖章，与其余回报同一路径）。
func (m *SessionManager) scanFoldersAndReport(requestID string) {
	infos := scanFolderIndex(m.projectsRoot, m.cfg.Folders, m.cfg.Log)
	m.SendFrame(agentserver.Frame{
		Type:        agentserver.FrameFoldersReport,
		RequestID:   requestID,
		FolderInfos: infos,
	})
}

// scanFolderIndex 枚举 roots 的全部子树（与可续开扫描同上限：隐藏目录剪
// 掉、符号链接不跟进、深度 ≤4、目录 ≤1000），对每个目录数其直属 *.jsonl。
// 只列目录名（不读内容）；计数为 0 的目录不上报；按 folder 排序。
func scanFolderIndex(projectsRoot string, roots []string, log *slog.Logger) []agentserver.FolderInfo {
	if log == nil {
		log = slog.Default()
	}
	seen := map[string]bool{}
	var out []agentserver.FolderInfo
	for _, root := range roots {
		for _, dir := range subtreeDirs(root, maxResumableDepth, maxResumableDirs) {
			if seen[dir] {
				continue
			}
			seen[dir] = true
			count := countDirectTranscripts(filepath.Join(projectsRoot, encodeProjectDir(dir)))
			if count > 0 {
				out = append(out, agentserver.FolderInfo{Folder: dir, Count: count})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Folder < out[j].Folder })
	return out
}

// countDirectTranscripts 数编码目录下直属的 *.jsonl 文件（目录不存在/不可
// 读按 0——那只是“没有会话”的常见情形，不记噪声）。
func countDirectTranscripts(encodedDir string) int {
	entries, err := os.ReadDir(encodedDir)
	if err != nil {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(entry.Name()), ".jsonl") {
			count++
		}
	}
	return count
}
