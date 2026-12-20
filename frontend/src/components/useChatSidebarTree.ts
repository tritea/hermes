// 侧栏对话树的装配与分页（票 45 的懒加载语义原样保留；票 55 改产出递归
// 渲染段；票 68 统一对话：去掉页签，目录里的行来自统一对话列表与电脑扫描
// 两段数据的合并）。从 ChatSidebar 拆出的职责：展开状态、每目录的分页状态、
// 取数（缓存 → 首页 → 续页）、滚动到底续页与渲染段装配（chatSidebarModel 的
// sectionTree）。组件只接线；输入数组与对象全程不被改动（不可变约定）。
import { computed, ref } from 'vue'
import type { AgentFolder, AgentProxy, ResumablePage, ResumableSession } from '@/api/schema'
import type { Conversation } from '@/api/conversationSchema'
import { ApiError } from '@/api/client'
import { listConversations } from '@/api/agentConversations'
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

// CONVERSATION_FOLDER_LIMIT 单个目录一次取对话的上限（服务端单页上限 100；
// 票 68：目录对话按 page 翻页，扫描段按 offset 续页，两段各自还有余量时
// 由 loadMore 逐页取）。
const CONVERSATION_FOLDER_LIMIT = 100

// FolderPageState 是一个目录的数据状态：conversations 是统一对话列表中
// 该目录已加载的已知对话（listConversations，翻页合并），conversationTotal /
// conversationPage 是接口回的总数与最后加载的页码；items 是电脑扫描条目
// （可续开分页），offset / total 是扫描段的分页位置与总数；stale 表示扫描
// 段是远程助手离线时的最后快照。
export interface FolderPageState {
  conversations: Conversation[]
  conversationTotal: number
  conversationPage: number
  items: ResumableSession[]
  total: number
  offset: number
  stale: boolean
  loading: boolean
  loaded: boolean
}

export interface ChatSidebarTreeDeps {
  agentID: () => string
  selectedProxy: () => AgentProxy | undefined
  // conversations 选中助手首屏已加载的对话（搭目录树与范围外目录的行）。
  conversations: () => readonly Conversation[]
  // folderIndex 选中助手的轻量文件夹索引。
  folderIndex: () => readonly AgentFolder[]
  t: Translate
  toast: (message: string) => void
}

// isAgentOffline 远程助手离线的 409（没有扫描快照时）：不报错，保留已有行。
function isAgentOffline(err: unknown): boolean {
  return err instanceof ApiError && err.code === 'agent_offline'
}

// conversationsHasMore 目录已知对话还有没有下一页：接口回的 total 与已加
// 载条数（以及最后加载页）都指示有余量才算。
function conversationsHasMore(page: FolderPageState): boolean {
  return (
    page.conversations.length < page.conversationTotal &&
    page.conversationPage * CONVERSATION_FOLDER_LIMIT < page.conversationTotal
  )
}

export function useChatSidebarTree(deps: ChatSidebarTreeDeps) {
  // expanded 已展开的目录（归一化键）：树的展开状态只活在组件里，不落路由
  // （刷新回默认折叠是可接受的，票 45）。
  const expanded = ref<ReadonlySet<string>>(new Set())
  const pages = ref<Readonly<Record<string, FolderPageState>>>({})

  // folderRequestable 该目录能否取数（票 52 修订；票 68 审查：离线也允许）：
  // 必须在选中助手的允许文件夹子树内（与 pathInSubtree 同一判定）。离线
  // 助手仍可发请求——服务器回最后一次扫描的快照（stale）或 409
  // agent_offline（由调用方静默处理、保留已有行）。
  function folderRequestable(path: string): boolean {
    const proxy = deps.selectedProxy()
    if (proxy === undefined || path === '') return false
    return folderOptions(proxy).some((root) => pathInSubtree(path, root))
  }

  // treeEntries 文件夹树（票 68）：合并文件夹索引与已加载对话的目录；
  // 无目录的对话进“未知目录”兜底节点（空路径节点）。
  const tree = computed(() => {
    const sessions = deps.conversations()
    const base = folderEntries(deps.folderIndex(), sessions)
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
  // 行视图、徽标、分页状态与 stale 标记都从当前快照取。
  function resolveSection(path: string): SectionData {
    const expandable = folderRequestable(path)
    if (path === '') {
      return {
        badge: rowsFor('').length,
        rows: rowsFor(''),
        loading: false,
        loaded: true,
        hasMore: false,
        expandable,
        stale: false,
      }
    }
    const page = pageAt(path)
    const badge = page !== undefined && page.loaded ? Math.max(page.total, page.conversationTotal) : null
    return {
      badge,
      rows: rowsFor(path),
      loading: page?.loading === true,
      loaded: page?.loaded === true,
      hasMore:
        page !== undefined &&
        page.loaded &&
        (conversationsHasMore(page) || pageHasMore({ offset: page.offset, items: page.items, total: page.total })),
      expandable,
      stale: page?.stale === true,
    }
  }

  // ownCounts 文件夹索引的“自有会话数”（票 55 修订）：折叠过路链的判定
  // 材料——索引计数 > 0 的目录有自己的会话，不能并进链尾（会藏行）。
  const ownCounts = computed(() => indexOwnCounts(deps.folderIndex()))

  // folderRoots 补祖先段时的边界（票 55 修订）：选中助手的允许文件夹——
  // 过路目录不在树里时，允许根仍是“从哪儿开始省略”的真实边界。
  const folderRoots = computed(() => folderOptions(deps.selectedProxy()))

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

  // rowsFor 一个目录的行视图（票 68）：目录已加载用接口取回的对话，否则用
  // 首屏已加载对话里该目录的行（加载中/范围外/兜底目录）；电脑扫描段合并
  // 进来，按 conversation_id 去重与同名短标识在纯模型里做。
  function rowsFor(path: string): SidebarRowView[] {
    const key = path === '' ? '' : normalizePath(path)
    const page = pageAt(path)
    const known =
      page !== undefined && page.loaded
        ? page.conversations
        : deps.conversations().filter((conv) => normalizePath(sessionFolder(conv)) === key)
    return folderRows(known, page?.items ?? [], new Date(), deps.t)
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
    return !folderRequestable(path) || expanded.value.has(normalizePath(path))
  }

  // toggleFolder 折叠/展开：展开且是可请求的真实目录时取第一页（缓存命中
  // 直接填，不重拉）。票 52：范围外的目录不可展开（没有箭头、点击无动
  // 作），也就不会发出会 409 的请求。折叠保留已取数据，再展开不闪空。
  function toggleFolder(path: string): void {
    if (!folderRequestable(path)) return
    const key = normalizePath(path)
    const next = new Set(expanded.value)
    if (next.has(key)) next.delete(key)
    else next.add(key)
    expanded.value = next
    if (next.has(key)) void loadFolderRows(path)
  }

  // loadFolderRows 取某目录的第一页（票 68）：统一对话列表的该目录对话
  // （listConversations）与电脑扫描页一起落 pages[path]。已有状态（加载过
  // 或加载中）不重取；扫描页先查小缓存，命中直接填。离线时扫描接口可能
  // 回最后一次快照（stale=true）或 409 agent_offline——后者不报错、保留
  // 已有行。其余失败 toast 服务端消息（离线/范围外都可读）。
  async function loadFolderRows(path: string): Promise<void> {
    if (!folderRequestable(path)) return
    const key = normalizePath(path)
    const current = pages.value[key]
    if (current !== undefined && (current.loaded || current.loading)) return
    const agentId = deps.agentID()
    if (agentId === '') return
    const cacheKey = `${agentId}|${key}`
    const cached = resumablePageCache.get(cacheKey)
    const keptConversations = current?.conversations ?? []
    const keptConvTotal = current?.conversationTotal ?? 0
    const keptConvPage = current?.conversationPage ?? 1
    const keptItems = cached?.items ?? current?.items ?? []
    const keptTotal = cached?.total ?? current?.total ?? 0
    const keptOffset = cached?.offset ?? current?.offset ?? 0
    const keptStale = current?.stale ?? false
    setPage(path, {
      conversations: keptConversations,
      conversationTotal: keptConvTotal,
      conversationPage: keptConvPage,
      items: keptItems,
      total: keptTotal,
      offset: keptOffset,
      stale: keptStale,
      loading: true,
      loaded: false,
    })
    try {
      const scanPromise: Promise<ResumablePage | null> =
        cached !== undefined
          ? Promise.resolve<ResumablePage | null>(cached)
          : listResumableSessions(agentId, path, { offset: 0, limit: AGENT_PAGE_LIMIT, subtree: false }).catch(
              (err: unknown) => {
                if (isAgentOffline(err)) return null
                throw err
              },
            )
      const [scan, convPage] = await Promise.all([
        scanPromise,
        listConversations({ agent_id: agentId, folder: path, subtree: 0, limit: CONVERSATION_FOLDER_LIMIT }),
      ])
      // 只拦助手切换：回来的数据照样落库——否则状态停在 loading，再展开
      // 会被“加载中”挡住，永远取不到。
      if (deps.agentID() !== agentId) return
      if (scan !== null && cached === undefined) resumablePageCache.set(cacheKey, scan)
      setPage(path, {
        conversations: convPage.items,
        conversationTotal: convPage.total,
        conversationPage: convPage.page > 0 ? convPage.page : 1,
        items: scan?.items ?? keptItems,
        total: scan?.total ?? keptTotal,
        offset: scan?.offset ?? keptOffset,
        stale: scan?.stale === true,
        loading: false,
        loaded: true,
      })
    } catch (err) {
      if (deps.agentID() !== agentId) return
      if (isAgentOffline(err)) {
        // 离线且服务端没有扫描快照：不报错，保留已有行；目录之后可再试。
        setPage(path, {
          conversations: keptConversations,
          conversationTotal: keptConvTotal,
          conversationPage: keptConvPage,
          items: keptItems,
          total: keptTotal,
          offset: keptOffset,
          stale: keptStale,
          loading: false,
          loaded: current?.loaded ?? false,
        })
        return
      }
      // 失败不算“已加载”：折叠再展开可重试。
      setPage(path, {
        conversations: [],
        conversationTotal: 0,
        conversationPage: 1,
        items: [],
        total: 0,
        offset: 0,
        stale: false,
        loading: false,
        loaded: false,
      })
      deps.toast(err instanceof ApiError ? err.message : deps.t('common.loadFailed'))
    }
  }

  // mergeConversations 合并两页已知对话并按行 ID 去重（翻页期间数据变动
  // 时不重复）。
  function mergeConversations(previous: readonly Conversation[], next: readonly Conversation[]): Conversation[] {
    const seen = new Set(previous.map((item) => item.id))
    const merged = [...previous]
    for (const item of next) {
      if (seen.has(item.id)) continue
      seen.add(item.id)
      merged.push(item)
    }
    return merged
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

  // loadMore 取下一页（票 68）：已知对话还有下一页先翻对话列表（新一页
  // 合并进来，扫描条目随之认领）；否则翻扫描段。只对已加载且有余量的目
  // 录发；成功的合并快照回写缓存，重展开时直接是全量。
  async function loadMore(path: string): Promise<void> {
    if (!folderRequestable(path)) return
    const key = normalizePath(path)
    const current = pages.value[key]
    if (current === undefined || !current.loaded || current.loading) return
    const moreConversations = conversationsHasMore(current)
    const moreScan = pageHasMore({ offset: current.offset, items: current.items, total: current.total })
    if (!moreConversations && !moreScan) return
    const agentId = deps.agentID()
    if (agentId === '') return
    setPage(path, { ...current, loading: true })
    try {
      if (moreConversations) {
        const nextPage = current.conversationPage + 1
        const convPage = await listConversations({
          agent_id: agentId,
          folder: path,
          subtree: 0,
          page: nextPage,
          limit: CONVERSATION_FOLDER_LIMIT,
        })
        if (deps.agentID() !== agentId) return
        const merged = mergeConversations(current.conversations, convPage.items)
        setPage(path, {
          ...current,
          conversations: merged,
          conversationTotal: convPage.total,
          conversationPage: convPage.page > 0 ? convPage.page : nextPage,
          loading: false,
        })
        return
      }
      const offset = nextOffset({ offset: current.offset, items: current.items })
      const page = await listResumableSessions(agentId, path, { offset, limit: AGENT_PAGE_LIMIT, subtree: false })
      if (deps.agentID() !== agentId) return
      const merged = mergeItems(current.items, page.items)
      resumablePageCache.set(`${agentId}|${key}`, { ...page, items: merged })
      setPage(path, {
        ...current,
        items: merged,
        total: page.total,
        offset: page.offset,
        stale: page.stale === true || current.stale,
        loading: false,
        loaded: true,
      })
    } catch (err) {
      if (deps.agentID() !== agentId) return
      setPage(path, { ...current, loading: false })
      if (isAgentOffline(err)) return
      deps.toast(err instanceof ApiError ? err.message : deps.t('common.loadFailed'))
    }
  }

  // onTreeScroll 滚动到底取下一页（票 45）：整棵树是唯一的滚动容器——到
  // 底时给所有已展开且还有余量的目录续页，近了 32px 就算到底。
  function onTreeScroll(event: Event): void {
    const el = event.currentTarget as HTMLElement | null
    if (el === null) return
    if (el.scrollTop + el.clientHeight < el.scrollHeight - 32) return
    for (const path of collectMorePaths(sections.value)) void loadMore(path)
  }

  // expandedRealPaths 展开中的真实目录（刷新时逐个重取第一页）。
  function expandedRealPaths(): string[] {
    const out: string[] = []
    for (const section of sections.value) {
      if (section.node.path !== '' && expanded.value.has(section.key)) out.push(section.node.path)
    }
    return out
  }

  return {
    expanded,
    pages,
    tree,
    sections,
    rowsFor,
    isExpanded,
    toggleFolder,
    loadFolderRows,
    loadMore,
    onTreeScroll,
    reset,
    resetPages,
    expandedRealPaths,
  }
}