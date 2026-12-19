// 侧栏会话树的装配与分页（票 45 的懒加载语义原样保留；票 55 改产出递归
// 渲染段）。从 ChatSidebar 拆出的职责：展开状态、每目录的分页状态、取数
// （缓存 → 首页 → 续页）、滚动到底续页与渲染段装配（chatSidebarModel 的
// sectionTree）。组件只接线；输入数组与对象全程不被改动（不可变约定）。
import { computed, ref } from 'vue'
import type { AgentFolder, AgentProxy, ResumablePage, ResumableSession, SessionSummary } from '@/api/schema'
import { ApiError } from '@/api/client'
import { AGENT_PAGE_LIMIT, listResumableSessions } from '@/api/endpoints'
import { resumablePageCache } from '@/components/chatSidebarCache'
import { folderOptions } from '@/components/agentPanelModel'
import { pathInSubtree, type Translate } from '@/components/chatWorkspaceModel'
import {
  collectMorePaths,
  compactFolderTree,
  folderEntries,
  folderRows,
  folderTree,
  indexOwnCounts,
  nextOffset,
  pageHasMore,
  normalizePath,
  sectionTree,
  sessionFolder,
  withInheritedAncestors,
  type SectionData,
  type SidebarRowView,
} from '@/components/chatSidebarModel'

// FolderPageState 是一个目录的对话分页状态：items 已合并的条目、offset 是
// 最后一页的起点、loaded 标记收过第一页（空目录也渲染“暂无对话”）。
export interface FolderPageState {
  items: ResumableSession[]
  total: number
  offset: number
  loading: boolean
  loaded: boolean
}

export interface ChatSidebarTreeDeps {
  agentID: () => string
  tab: () => 'chat' | 'local'
  selectedProxy: () => AgentProxy | undefined
  // tabSessions 当前页签（聊天页签还按助手过滤）的已知会话。
  tabSessions: () => readonly SessionSummary[]
  // folderIndex 选中助手的轻量文件夹索引（聊天页签）。
  folderIndex: () => readonly AgentFolder[]
  // hiddenKeys 已加载 hooks 会话的键（票 47 兜底）。
  hiddenKeys: () => ReadonlySet<string>
  t: Translate
  toast: (message: string) => void
}

export function useChatSidebarTree(deps: ChatSidebarTreeDeps) {
  // expanded 已展开的目录（归一化键）：树的展开状态只活在组件里，不落路由
  // （刷新回默认折叠是可接受的，票 45）。
  const expanded = ref<ReadonlySet<string>>(new Set())
  const pages = ref<Readonly<Record<string, FolderPageState>>>({})

  // folderRequestable 该目录能否向电脑取数（票 52 修订）：必须在选中助手
  // 的允许文件夹子树内（与 pathInSubtree 同一判定），且助手在线。
  function folderRequestable(path: string): boolean {
    const proxy = deps.selectedProxy()
    if (proxy === undefined || proxy.online !== true || path === '') return false
    return folderOptions(proxy).some((root) => pathInSubtree(path, root))
  }

  // folderExpandable 文件夹能否展开（票 52）：聊天页签只允许可请求的目录；
  // 兜底目录（空路径）没有可取的电脑记录，视作已展开。
  function folderExpandable(path: string): boolean {
    return deps.tab() !== 'chat' || path === '' || folderRequestable(path)
  }

  // treeEntries 文件夹树：聊天页签合并文件夹索引与已知目录，本机页签只看
  // 已知目录；无目录的会话进“未知目录”兜底节点（空路径节点）。
  const tree = computed(() => {
    const sessions = deps.tabSessions()
    const base = deps.tab() === 'chat' ? folderEntries(deps.folderIndex(), sessions) : folderEntries([], sessions)
    const unknown = sessions.filter((session) => sessionFolder(session) === '').length
    return folderTree(unknown > 0 ? [...base, { folder: '', count: unknown }] : base)
  })

  // pageAt / setPage 按归一化目录键读写分页状态；整表替换（不可变）。
  function pageAt(path: string): FolderPageState | undefined {
    return pages.value[normalizePath(path)]
  }

  function setPage(path: string, state: FolderPageState): void {
    pages.value = { ...pages.value, [normalizePath(path)]: state }
  }

  // resolveSection 一个目录的渲染段数据（chatSidebarModel.sectionTree 注入）：
  // 行视图、徽标与分页状态都从当前快照取。
  function resolveSection(path: string): SectionData {
    const expandable = folderExpandable(path)
    if (path === '') {
      return { badge: rowsFor('').length, rows: rowsFor(''), loading: false, loaded: true, hasMore: false, expandable }
    }
    const page = pageAt(path)
    const badge =
      page !== undefined && page.loaded ? page.total : deps.tab() === 'local' ? rowsFor(path).length : null
    return {
      badge,
      rows: rowsFor(path),
      loading: page?.loading === true,
      loaded: page?.loaded === true,
      hasMore: page !== undefined && page.loaded && pageHasMore({ offset: page.offset, items: page.items, total: page.total }),
      expandable,
    }
  }

  // ownCounts 文件夹索引的“自有会话数”（票 55 修订）：折叠过路链的判定
  // 材料——索引计数 > 0 的目录有自己的会话，不能并进链尾（会藏行）。
  const ownCounts = computed(() => indexOwnCounts(deps.folderIndex()))

  // folderRoots 补祖先段时的边界（票 55 修订）：聊天页签用选中助手的允许
  // 文件夹——过路目录不在树里时，允许根仍是“从哪儿开始省略”的真实边界；
  // 本机页签没有允许根概念，用已知会话目录自身：本机树的根本来就是会话
  // 目录，标签保持裸末段（压缩链的语义不变）。
  const folderRoots = computed(() =>
    deps.tab() === 'chat'
      ? folderOptions(deps.selectedProxy())
      : [...new Set(deps.tabSessions().map(sessionFolder).filter((path) => path !== ''))],
  )

  // sections 递归渲染段（票 55）：folderRows 的行 + 子文件夹段，先会话后
  // 子文件夹；不可展开的目录视作已展开（sectionTree 的语义）。装配前先补
  // 回被省略的祖先段（索引只含有会话的目录，过路目录没有节点；票 55
  // 修订），再把过路文件夹链并成一行：合并节点的键 = 链尾真实路径，懒加
  // 载、范围外判定、展开状态与徽标语义都不变。
  const sections = computed(() =>
    sectionTree(
      compactFolderTree(withInheritedAncestors(tree.value, folderRoots.value), ownCounts.value),
      expanded.value,
      0,
      resolveSection,
    ),
  )

  // rowsFor 一个目录的行视图：当前页签的已知会话 + （聊天页签）电脑上的
  // 对话分页；同键去重与同名短标识在纯模型里做。
  function rowsFor(path: string): SidebarRowView[] {
    const key = path === '' ? '' : normalizePath(path)
    const known = deps.tabSessions().filter((session) => normalizePath(sessionFolder(session)) === key)
    const page = deps.tab() === 'chat' ? (pageAt(path)?.items ?? []) : []
    return folderRows(known, page, new Date(), deps.t, deps.hiddenKeys())
  }

  // reset 清空展开与分页（切换助手时用）：缓存不清，重展开不闪空。
  function reset(): void {
    expanded.value = new Set()
    pages.value = {}
  }

  // resetPages 只清分页、保留展开（票 55 审查 ②）：手动刷新与停止全部后
  // 各展开目录重新请求第一页，但用户展开到哪里的阅读位置不动。
  function resetPages(): void {
    pages.value = {}
  }

  // isExpanded 目录是否展开：不可展开的目录与兜底节点视作已展开。
  function isExpanded(path: string): boolean {
    return !folderExpandable(path) || expanded.value.has(normalizePath(path))
  }

  // toggleFolder 折叠/展开：展开且是聊天页签的真实目录时取第一页（缓存
  // 命中直接填，不重拉）。票 52：范围外的目录不可展开（没有箭头、点击无
  // 动作），也就不会发出会 409 的请求。折叠保留已取数据，再展开不闪空。
  function toggleFolder(path: string): void {
    if (path === '' || !folderExpandable(path)) return
    const key = normalizePath(path)
    const next = new Set(expanded.value)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    expanded.value = next
    if (next.has(key) && deps.tab() === 'chat') void ensureFirstPage(path)
  }

  // ensureFirstPage 取某目录的第一页：已有状态（加载过或加载中）不重取；
  // 先查小缓存，命中直接填。失败 toast 服务端消息（离线/范围外都可读），
  // 保留已知行。
  async function ensureFirstPage(path: string): Promise<void> {
    if (!folderRequestable(path)) return
    const key = normalizePath(path)
    const current = pages.value[key]
    if (current !== undefined && (current.loaded || current.loading)) return
    const agentId = deps.agentID()
    if (agentId === '') return
    const cacheKey = `${agentId}|${key}`
    const cached = resumablePageCache.get(cacheKey)
    if (cached !== undefined) {
      setPage(path, { items: cached.items, total: cached.total, offset: cached.offset, loading: false, loaded: true })
      return
    }
    setPage(path, { items: [], total: 0, offset: 0, loading: true, loaded: false })
    try {
      const page: ResumablePage = await listResumableSessions(agentId, path, { offset: 0, limit: AGENT_PAGE_LIMIT, subtree: false })
      // 只拦助手切换：页签切换期间回来的数据照样落库——否则状态停在
      // loading，切回聊天页签时再展开会被“加载中”挡住，永远取不到。
      if (deps.agentID() !== agentId) return
      resumablePageCache.set(cacheKey, page)
      setPage(path, { items: page.items, total: page.total, offset: page.offset, loading: false, loaded: true })
    } catch (err) {
      if (deps.agentID() !== agentId) return
      // 失败不算“已加载”：折叠再展开可重试。
      setPage(path, { items: [], total: 0, offset: 0, loading: false, loaded: false })
      deps.toast(err instanceof ApiError ? err.message : deps.t('common.loadFailed'))
    }
  }

  // mergeItems 合并两页并按会话 ID 去重（服务端翻页期间数据变动时不重复）。
  function mergeItems(previous: readonly ResumableSession[], next: readonly ResumableSession[]): ResumableSession[] {
    const seen = new Set(previous.map((item) => item.session_id))
    const merged = [...previous]
    for (const item of next) {
      if (seen.has(item.session_id)) continue
      seen.add(item.session_id)
      merged.push(item)
    }
    return merged
  }

  // loadMore 取下一页：只对已加载且还有余量的目录发；成功的合并快照回写
  // 缓存，重展开时直接是全量。
  async function loadMore(path: string): Promise<void> {
    if (!folderRequestable(path)) return
    const key = normalizePath(path)
    const current = pages.value[key]
    if (current === undefined || !current.loaded || current.loading) return
    if (!pageHasMore({ offset: current.offset, items: current.items, total: current.total })) return
    const agentId = deps.agentID()
    if (agentId === '') return
    const offset = nextOffset({ offset: current.offset, items: current.items })
    setPage(path, { ...current, loading: true })
    try {
      const page = await listResumableSessions(agentId, path, { offset, limit: AGENT_PAGE_LIMIT, subtree: false })
      if (deps.agentID() !== agentId) return
      const merged = mergeItems(current.items, page.items)
      resumablePageCache.set(`${agentId}|${key}`, { ...page, items: merged })
      setPage(path, { items: merged, total: page.total, offset: page.offset, loading: false, loaded: true })
    } catch (err) {
      if (deps.agentID() !== agentId) return
      setPage(path, { ...current, loading: false })
      deps.toast(err instanceof ApiError ? err.message : deps.t('common.loadFailed'))
    }
  }

  // onTreeScroll 滚动到底取下一页（票 45）：整棵树是唯一的滚动容器——到
  // 底时给所有已展开且还有余量的目录续页，近了 32px 就算到底。
  function onTreeScroll(event: Event): void {
    if (deps.tab() !== 'chat') return
    const el = event.currentTarget as HTMLElement | null
    if (el === null) return
    if (el.scrollTop + el.clientHeight < el.scrollHeight - 32) return
    for (const path of collectMorePaths(sections.value)) void loadMore(path)
  }

  // expandedRealPaths 展开中的真实目录（刷新时逐个重取第一页）。
  function expandedRealPaths(): string[] {
    const out: string[] = []
    for (const section of sections.value) {
      if (section.node.path !== '' && deps.tab() === 'chat' && expanded.value.has(section.key)) out.push(section.node.path)
    }
    return out
  }

  return {
    expanded,
    pages,
    tree,
    sections,
    rowsFor,
    folderExpandable,
    isExpanded,
    toggleFolder,
    ensureFirstPage,
    loadMore,
    onTreeScroll,
    reset,
    resetPages,
    expandedRealPaths,
  }
}
