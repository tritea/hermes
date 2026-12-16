// 侧栏数据的模块级小缓存（remote-agent 票 45，spec 决策 51）：文件夹索引
// 与各目录的对话分页缓存 60 秒（最多 200 条），切代理/离开再回来都不重拉；
// 只在过期或超限时丢。放在组件外——路由来回（对话 ↔ 列表）会重挂侧栏，
// 实例内的缓存活不过一次导航，模块级才能兑现“只求不每次重拉”。
//
// 数据按（助手, 目录）作键：不同助手的同一路径是两台机器上的不同目录。
import type { AgentFolder, ResumablePage } from '@/api/schema'
import { createMemoryCache } from '@/utils/memoryCache'

// folderIndexCache：agent_id → 该助手的文件夹索引。
export const folderIndexCache = createMemoryCache<string, AgentFolder[]>()

// resumablePageCache：`${agent_id}|${归一目录}` → 该目录的对话分页（含已
// 加载的后续页——合并后的快照，重展开时不用从头再翻）。
export const resumablePageCache = createMemoryCache<string, ResumablePage>()

// resetChatSidebarCache 清空两处缓存（手动刷新用；测试也用它隔离用例）。
export function resetChatSidebarCache(): void {
  folderIndexCache.clear()
  resumablePageCache.clear()
}