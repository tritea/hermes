<script setup lang="ts">
// 聊天式侧栏（remote-agent 票 45，spec 决策 51；票 52 修订：两层钻取）。
// 自上而下——标题栏（对话 / 全屏 / 刷新 / 新对话）、聊天 | 本机对话两个
// 页签。聊天页签分两层：第一层是助手列表（每台电脑/助手一行，含离线），
// 点进去是第二层——该助手的会话树（返回行 + 助手名 + 按文件夹成组）。
// **选中的助手在路由里**（`agent` 查询参数，由工作台传入/上抛）：返回就是
// 去掉参数，系统返回键、刷新、深链都对得上，组件内不存层级状态。
//
// 懒加载三层（票 45）：打开只取 /sessions 第一页与轻量文件夹索引；文件夹
// 展开才按目录取电脑上的对话（分页，subtree=0，滚动到底再取）；对话内容
// 进入 /chat/:id 才加载（不属于本组件）。拉到的索引与分页进模块级小缓存
// （60 秒 / 200 条），路由来回不重拉。
//
// 点一条对话（票 45，评审后）：已知行且电脑上没有同键副本 → 唯一动作就是
// 继续，直接进入对话；只在电脑上（或已知但电脑上还有一份）→ 弹底部动作
// 面板，按情况给“继续对话 / 接管 / 复制一份继续”。拒绝签名档（未配对 +
// 要求签名）时 toast 去配对或用 HTTPS——与既有续开同一判定。行级停止失败
// toast 服务端文案（票 45 的明确要求，不再静默）。
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { showConfirmDialog, showToast } from 'vant'
import { ApiError } from '@/api/client'
import {
  AGENT_PAGE_LIMIT,
  interruptSession,
  listAgentFolders,
  listAgentProxies,
  listClaudeSessions,
  listResumableSessions,
  resumeAgentSession,
  stopAllAgentSessions,
} from '@/api/endpoints'
import type { AgentFolder, AgentProxy, ResumableSession, SessionSummary } from '@/api/schema'
import ChatActionPanel from '@/components/ChatActionPanel.vue'
import ChatNewConversationPanel from '@/components/ChatNewConversationPanel.vue'
import ChatSidebarRow from '@/components/ChatSidebarRow.vue'
import { folderIndexCache, resumablePageCache, resetChatSidebarCache } from '@/components/chatSidebarCache'
import {
  assistantSessions,
  folderCoveredBy,
  folderEntries,
  folderRows,
  folderTree,
  hookSessionKeys,
  nextOffset,
  normalizePath,
  pageHasMore,
  sessionFolder,
  sessionsForTab,
  visibleFolders,
} from '@/components/chatSidebarModel'
import type { SidebarRowView, SidebarTab } from '@/components/chatSidebarModel'
import { folderOptions, onlineAgents, proxyDisplayName, resumeTargetId } from '@/components/agentPanelModel'
import { commandAuth, proxySigningStateOf } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_RESUME } from '@/security/signing'
import { isFullscreenSupported, toggleFullscreen } from '@/utils/fullscreen'

const props = defineProps<{
  // currentId 当前打开的会话行 ID（已知行高亮）。
  currentId: string
  // refreshToken 父层的轮次信号计数：变化时静默重拉第一页（状态徽标保真）。
  refreshToken?: number
  // agentID 路由里选中的助手（`/chat?agent=<agent_id>`）；空串 = 助手
  // 列表层。层级只由这个值决定（票 52 修订：选进路由，页面内不存 level）。
  agentID?: string
}>()

const emit = defineEmits<{ open: [id: string]; selectAgent: [id: string]; backAgents: [] }>()

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()

// SESSION_PAGE_LIMIT 会话首页的页大小（票 45：只取第一页，按页签过滤）。
const SESSION_PAGE_LIMIT = 50

type LoadState = 'loading' | 'ready' | 'error'

// FolderPageState 是一个目录的对话分页状态：items 已合并的条目、offset 是
// 最后一页的起点、loaded 标记收过第一页（空目录也渲染“暂无对话”）。
interface FolderPageState {
  items: ResumableSession[]
  total: number
  offset: number
  loading: boolean
  loaded: boolean
}

const tab = ref<SidebarTab>('chat')
const proxies = ref<AgentProxy[] | null>(null)
// proxiesLoaded 区分“还在拉”与“旧服务端没有该端点”（null）：加载完成前
// 不渲染任何一层，避免先闪一下旧形态的树再切成助手列表。
const proxiesLoaded = ref(false)
const sessions = ref<SessionSummary[]>([])
const sessionsState = ref<LoadState>('loading')
const folderIndex = ref<AgentFolder[]>([])
const folderState = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
// expanded 已展开的目录（归一化键）：树的展开状态只活在组件里，不落路由
// （刷新回默认折叠是可接受的，票 45 要的是“不再有页内层级”）。
const expanded = ref<ReadonlySet<string>>(new Set())
const pages = ref<Readonly<Record<string, FolderPageState>>>({})
const stoppingIds = ref<ReadonlySet<string>>(new Set())
// stoppedIds 已成功停止、状态尚未回流的行（评审：停止按钮在轮次信号到达
// 前还在，用户再点不能发第二次中断；行的状态一变就解除）。
const stoppedIds = ref<ReadonlySet<string>>(new Set())
const stoppingAll = ref(false)
const actionRow = ref<SidebarRowView | null>(null)
const actionFolder = ref('')
const actionBusy = ref(false)
const newOpen = ref(false)
const fullscreenSupported = ref(isFullscreenSupported())

const agentList = computed(() => proxies.value ?? [])
const onlineList = computed(() => onlineAgents(agentList.value))
// selectedProxy 路由选中的助手：找不到（参数失效/旧服务端）就回到第一层。
const selectedProxy = computed(() => agentList.value.find((proxy) => proxy.agent_id === (props.agentID ?? '')))
// level 聊天页签的层级：assistant = 该助手的会话树；list = 助手列表。
// 本机页签没有层级（内容与助手无关）。
const level = computed<'list' | 'assistant'>(() =>
  tab.value === 'chat' && selectedProxy.value !== undefined ? 'assistant' : 'list',
)
// showAssistantList 第一层只在聊天页签、有助手、且没有选中助手时渲染。
const showAssistantList = computed(
  () => tab.value === 'chat' && proxiesLoaded.value && proxies.value !== null && level.value === 'list',
)
// showTree 会话树：本机页签照常；聊天页签在第二层；旧服务端没有助手通道
// （加载完成后 proxies=null）时回落成“全部远程会话”的旧形态。
const showTree = computed(
  () =>
    tab.value === 'local' ||
    level.value === 'assistant' ||
    (tab.value === 'chat' && proxiesLoaded.value && proxies.value === null),
)
const noAgents = computed(() => proxies.value !== null && proxies.value.length === 0)
// 助手离线或文件夹索引取不到：第二层给一行提示，已有行照常显示。
const offlineHint = computed(() => {
  if (tab.value !== 'chat' || level.value !== 'assistant') return false
  if (folderState.value === 'error') return true
  return selectedProxy.value?.online !== true
})

// tabSessions 当前页签的会话（聊天=远程来源；本机=hook 来源，互不混入）。
// 票 52：聊天页签再按选中助手收窄（token_name 对助手名）——助手就是列表
// 的划分单位；本机页签不受影响（hook 会话没有助手归属）。
const tabSessions = computed(() => {
  const scoped = sessionsForTab(sessions.value, tab.value)
  if (tab.value !== 'chat') return scoped
  return assistantSessions(scoped, selectedProxy.value?.name ?? '')
})

// folderRequestable 该目录能否向电脑取数（票 52 修订）：必须在选中助手的
// 允许文件夹子树内（与 pathInSubtree 同一判定），且助手在线。会话的 cwd
// 可能来自别的助手/范围之外，离线时代理也不该被叫醒——不满足就只展示
// 本地已有的已知行，不发请求也就没有误导的 409 toast。
function folderRequestable(path: string): boolean {
  const proxy = selectedProxy.value
  if (proxy === undefined || proxy.online !== true || path === '') return false
  return folderCoveredBy(folderOptions(proxy), path)
}

// folderExpandable 文件夹能否展开：聊天页签只允许可请求的目录；兜底目录
// （空路径）没有可取的电脑记录，视作已展开。其余目录没有展开箭头，只展示
// 已知行。
function folderExpandable(path: string): boolean {
  return tab.value !== 'chat' || path === '' || folderRequestable(path)
}

// hiddenHookKeys 已加载 hook 会话的键（票 47 兜底）：服务端升级前，可续开
// 扫描会把 hook 会话的 transcript 也列出来——命中的电脑条目在聊天页签不
// 渲染（它们归“本机对话”，点进去也没有可进入的会话行）。
const hiddenHookKeys = computed(() => hookSessionKeys(sessions.value))

// tree 文件夹树：聊天页签合并文件夹索引与已知目录，本机页签只看已知目录；
// 无目录的会话进“未知目录”兜底节点（空路径节点，不取电脑记录）。
const tree = computed(() => folderTree(treeEntries.value))
const treeEntries = computed<AgentFolder[]>(() => {
  const base =
    tab.value === 'chat'
      ? folderEntries(folderIndex.value, tabSessions.value)
      : folderEntries([], tabSessions.value)
  const unknown = tabSessions.value.filter((session) => sessionFolder(session) === '').length
  return unknown > 0 ? [...base, { folder: '', count: unknown }] : base
})

const visible = computed(() => visibleFolders(tree.value, expanded.value))

// —— 数据加载：会话第一页、代理、文件夹索引 ——

// loadSessions 拉会话第一页：loading/error 状态机只在显式加载时翻转（手动
// 刷新闪骨架可接受）；失败 toast 服务端消息并给重试入口。
async function loadSessions(): Promise<void> {
  sessionsState.value = 'loading'
  try {
    sessions.value = await listClaudeSessions({ limit: SESSION_PAGE_LIMIT })
    sessionsState.value = 'ready'
  } catch (err) {
    sessionsState.value = 'error'
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// reloadSessionsQuiet 轮次信号后的静默重拉：失败保留旧行（列表是次级展示，
// 下一条信号再试），不闪 loading、不抢提示。
async function reloadSessionsQuiet(): Promise<void> {
  try {
    sessions.value = await listClaudeSessions({ limit: SESSION_PAGE_LIMIT })
  } catch {
    // best-effort：静默失败可接受。
  }
}

// loadProxies 拉助手面板：404/失败按不可用收（聊天页签回落旧形态）。
// 第二层时顺带取该助手的文件夹索引；助手列表层不需要索引。
async function loadProxies(): Promise<void> {
  try {
    proxies.value = await listAgentProxies()
  } catch {
    proxies.value = null
  } finally {
    proxiesLoaded.value = true
  }
  if (tab.value === 'chat' && (props.agentID ?? '') !== '') void loadFolderIndex()
}

// loadFolderIndex 取选中助手的轻量文件夹索引（缓存命中直接用）：离线/失败
// 按空索引收并置 error——提示行说明“文件夹列表暂时取不到”，不阻塞已知行。
async function loadFolderIndex(): Promise<void> {
  const agentId = props.agentID ?? ''
  if (agentId === '') {
    folderIndex.value = []
    folderState.value = 'idle'
    return
  }
  const cached = folderIndexCache.get(agentId)
  if (cached !== undefined) {
    folderIndex.value = cached
    folderState.value = 'ready'
    return
  }
  folderState.value = 'loading'
  try {
    const rows = await listAgentFolders(agentId)
    if ((props.agentID ?? '') !== agentId) return
    folderIndex.value = rows
    folderIndexCache.set(agentId, rows)
    folderState.value = 'ready'
  } catch {
    if ((props.agentID ?? '') !== agentId) return
    folderIndex.value = []
    folderState.value = 'error'
  }
}

// watch agentID（票 52 修订）：路由切换助手时清空展开与分页（缓存不清），
// 并取新助手的文件夹索引。返回列表层时索引清空。
watch(
  () => props.agentID ?? '',
  (next) => {
    expanded.value = new Set()
    pages.value = {}
    if (next !== '' && tab.value === 'chat') void loadFolderIndex()
    else {
      folderIndex.value = []
      folderState.value = 'idle'
    }
  },
)

// —— 文件夹展开与分页（票 45 ②③）——

// pageAt / setPage 按归一化目录键读写分页状态；整表替换（不可变）。
function pageAt(path: string): FolderPageState | undefined {
  return pages.value[normalizePath(path)]
}

function setPage(path: string, state: FolderPageState): void {
  pages.value = { ...pages.value, [normalizePath(path)]: state }
}

// isExpanded 目录是否展开（票 52）：空路径的兜底节点与范围外的目录始终
// 展开——它们没有可取的电脑记录，直接显示已知行；其余按用户点击的折叠
// 状态（默认全折叠）。
function isExpanded(path: string): boolean {
  return path === '' || !folderExpandable(path) || expanded.value.has(normalizePath(path))
}

// toggleFolder 折叠/展开：展开且是聊天页签的真实目录时取第一页（缓存命中
// 直接填，不重拉）。票 52：范围外的目录不可展开（没有箭头、点击无动作），
// 也就不会发出会 409 的请求。折叠保留已取数据，再展开不闪空。
function toggleFolder(path: string): void {
  if (path === '' || !folderExpandable(path)) return
  const key = normalizePath(path)
  const next = new Set(expanded.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expanded.value = next
  if (next.has(key) && tab.value === 'chat') void ensureFirstPage(path)
}

// ensureFirstPage 取某目录的第一页：已有状态（加载过或加载中）不重取；先查
// 小缓存，命中直接填。失败 toast 服务端消息（离线/白名单不符都可读），
// 保留已知行。
async function ensureFirstPage(path: string): Promise<void> {
  // 票 52：只在助手允许的文件夹子树内取数。会话的 cwd 可能来自范围之外
  // （树里仍有它的已知行），取数只会换来 409 与一条误导的 toast。
  if (!folderRequestable(path)) return
  const key = normalizePath(path)
  const current = pages.value[key]
  if (current !== undefined && (current.loaded || current.loading)) return
  const agentId = props.agentID ?? ''
  if (agentId === '') return
  const cacheKey = `${agentId}|${key}`
  const cached = resumablePageCache.get(cacheKey)
  if (cached !== undefined) {
    setPage(path, { items: cached.items, total: cached.total, offset: cached.offset, loading: false, loaded: true })
    return
  }
  setPage(path, { items: [], total: 0, offset: 0, loading: true, loaded: false })
  try {
    const page = await listResumableSessions(agentId, path, { offset: 0, limit: AGENT_PAGE_LIMIT, subtree: false })
    // 只拦助手切换：页签切换期间回来的数据照样落库——否则状态停在
    // loading，切回聊天页签时再展开会被“加载中”挡住，永远取不到。
    if ((props.agentID ?? '') !== agentId) return
    resumablePageCache.set(cacheKey, page)
    setPage(path, { items: page.items, total: page.total, offset: page.offset, loading: false, loaded: true })
  } catch (err) {
    if ((props.agentID ?? '') !== agentId) return
    // 失败不算“已加载”：折叠再展开可重试。
    setPage(path, { items: [], total: 0, offset: 0, loading: false, loaded: false })
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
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
  const agentId = props.agentID ?? ''
  if (agentId === '') return
  const offset = nextOffset({ offset: current.offset, items: current.items })
  setPage(path, { ...current, loading: true })
  try {
    const page = await listResumableSessions(agentId, path, { offset, limit: AGENT_PAGE_LIMIT, subtree: false })
    if ((props.agentID ?? '') !== agentId) return
    const merged = mergeItems(current.items, page.items)
    resumablePageCache.set(`${agentId}|${key}`, { ...page, items: merged })
    setPage(path, { items: merged, total: page.total, offset: page.offset, loading: false, loaded: true })
  } catch (err) {
    if ((props.agentID ?? '') !== agentId) return
    setPage(path, { ...current, loading: false })
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// folderLoading / folderLoaded / folderHasMore 模板友好的分页视图。
function folderLoading(path: string): boolean {
  return pageAt(path)?.loading === true
}

function folderLoaded(path: string): boolean {
  return pageAt(path)?.loaded === true
}

function folderHasMore(path: string): boolean {
  const page = pageAt(path)
  return page !== undefined && page.loaded && pageHasMore({ offset: page.offset, items: page.items, total: page.total })
}

// onTreeScroll 滚动到底取下一页（票 45：offset += limit，直到 total）。
// 评审：整棵树是唯一的滚动容器（文件夹内部不再套滚动），到底时给所有
// 已展开且还有余量的目录续页——近了 32px 就算到底。
function onTreeScroll(event: Event): void {
  if (tab.value !== 'chat') return
  const el = event.currentTarget as HTMLElement | null
  if (el === null) return
  if (el.scrollTop + el.clientHeight < el.scrollHeight - 32) return
  for (const item of visible.value) {
    if (item.node.path === '' || !expanded.value.has(item.key)) continue
    if (folderHasMore(item.node.path)) void loadMore(item.node.path)
  }
}

// folderBadge 文件夹右侧的会话数（评审）：首屏加载前列不出来就干脆不显示
// ——索引用的是电脑上的全部记录（hook 会话也在内），聊天页签只渲染远程行，
// 抄索引数字会出现“写着 7、展开只有 2”。加载后给服务端 total（该目录的权
// 威总数）。本机页签没有服务端分页，行本来就是全量已知行，直接给行数；
// 兜底目录（无 cwd）同理。
function folderBadge(path: string): number | null {
  if (path === '') return rowsFor('').length
  const page = pageAt(path)
  if (page !== undefined && page.loaded) return page.total
  return tab.value === 'local' ? rowsFor(path).length : null
}

// rowsFor 一个目录的行视图：当前页签的已知会话 + （聊天页签）电脑上的
// 对话分页；同键去重与只电脑标记在纯模型里做。
function rowsFor(path: string): SidebarRowView[] {
  const key = path === '' ? '' : normalizePath(path)
  const known = tabSessions.value.filter((session) => normalizePath(sessionFolder(session)) === key)
  const page = tab.value === 'chat' ? (pageAt(path)?.items ?? []) : []
  return folderRows(known, page, new Date(), t, hiddenHookKeys.value)
}

// —— 刷新 ——

// refreshAll 手动刷新（票 45 能力保留）：助手、会话第一页与文件夹索引都
// 重拉，清空两处缓存与分页；展开中的目录重取第一页。
async function refreshAll(): Promise<void> {
  resetChatSidebarCache()
  pages.value = {}
  await loadProxies()
  await loadSessions()
  for (const item of visible.value) {
    if (item.node.path !== '' && tab.value === 'chat' && expanded.value.has(item.key)) void ensureFirstPage(item.node.path)
  }
}

function goAccess(): void {
  void router.push('/tokens')
}

// —— 行级停止（票 45 ⑥）：失败必须 toast 服务端文案 ——

async function stopRow(row: SidebarRowView): Promise<void> {
  if (stoppingIds.value.has(row.id) || stoppedIds.value.has(row.id)) return
  stoppingIds.value = new Set([...stoppingIds.value, row.id])
  try {
    await interruptSession(row.id)
    // 成功即落定：行还显示“正在工作”（状态尚未回流）时再点也不过是重复
    // 打断；等状态变化（watch sessions）再解除。
    stoppedIds.value = new Set([...stoppedIds.value, row.id])
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('sessions.chatStopFailed'))
  } finally {
    stoppingIds.value = new Set([...stoppingIds.value].filter((id) => id !== row.id))
  }
}

// 停止落定的解除（评审）：列表刷新后行不再处于 running/waiting（或被移除）
// 就清掉按住标记——下一轮再进入运行态时停止键照常可用。
watch(sessions, (next) => {
  if (stoppedIds.value.size === 0) return
  const active = new Set(
    next.filter((item) => item.state === 'running' || item.state === 'waiting').map((item) => item.id),
  )
  const kept = [...stoppedIds.value].filter((id) => active.has(id))
  if (kept.length !== stoppedIds.value.size) stoppedIds.value = new Set(kept)
})

// stopAll 停止全部远程对话（票 23 语义随迁）：确认弹窗写明影响范围，按
// 条数提示并重拉列表。
async function stopAll(): Promise<void> {
  if (stoppingAll.value) return
  try {
    await showConfirmDialog({
      title: t('agentPanel.stopAllTitle'),
      message: t('agentPanel.stopAllWarn'),
      confirmButtonText: t('agentPanel.stopAllConfirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消
  }
  stoppingAll.value = true
  try {
    const res = await stopAllAgentSessions()
    showToast(t('agentPanel.stopAllDone', { n: res.stopped }))
    resumablePageCache.clear()
    pages.value = {}
    void reloadSessionsQuiet()
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    stoppingAll.value = false
  }
}

// —— 动作面板（票 45 ⑤）——

// openRow 点一条对话（评审）：已知行且电脑上没有同键副本 → 唯一动作就是
// 继续，直接进入对话（最高频路径不再多一次点击）；只在电脑上、或已知但
// 电脑上还有一份 → 弹底部动作面板，让用户选。
function openRow(row: SidebarRowView, folderPath: string): void {
  if (row.kind === 'known' && !row.onComputer) {
    emit('open', row.id)
    return
  }
  actionRow.value = row
  actionFolder.value = folderPath
}

function closeAction(): void {
  actionRow.value = null
  actionBusy.value = false
}

// signingCheck 续开/接管前的签名判定：要求签名而未配对时提示去配对（与
// 既有续开按钮同一口径），返回 null 表示不放行。
async function signingCheck(): Promise<ProxySigningState | null> {
  const signing = await proxySigningStateOf(selectedProxy.value)
  if (signing.blocked) {
    showToast(t(signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
    return null
  }
  return signing
}

// resumeRow 接管或复制一份（票 19 方案 C / 票 45）：接管先确认并发写风险，
// 两者都按当前助手签名；成功后导航到目标会话行。失败 toast 服务端消息。
async function resumeRow(row: SidebarRowView, mode: 'fork' | 'takeover'): Promise<void> {
  const item = row.resumable
  const proxy = selectedProxy.value
  if (item === null || proxy === undefined || actionBusy.value) return
  if (mode === 'takeover') {
    try {
      await showConfirmDialog({
        title: t('agentPanel.takeoverTitle'),
        message: t('agentPanel.takeoverWarn'),
        confirmButtonText: t('agentPanel.takeoverConfirm'),
        cancelButtonText: t('common.cancel'),
      })
    } catch {
      return // 用户取消：什么都不发
    }
  }
  const signing = await signingCheck()
  if (signing === null) return
  const folder = item.folder !== undefined && item.folder !== '' ? item.folder : actionFolder.value
  const agentId = proxy.agent_id
  actionBusy.value = true
  try {
    const auth =
      mode === 'fork'
        ? await commandAuth(signing, SIGN_ACTION_RESUME, { cwd: folder, fork: true, session_id: item.session_id })
        : await commandAuth(signing, SIGN_ACTION_RESUME, { cwd: folder, fork: false, session_id: item.session_id })
    const created =
      mode === 'fork'
        ? await resumeAgentSession({ agent_id: agentId, session_id: item.session_id, fork: true, folder, auth })
        : await resumeAgentSession({ agent_id: agentId, session_id: item.session_id, folder, mode: 'takeover', auth })
    closeAction()
    emit('open', resumeTargetId(created.claude_session_id, item.session_id))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.resumeFailed'))
  } finally {
    actionBusy.value = false
  }
}

// continueRow 继续对话：只对已知行成立（Hermes 行就是这条对话本身，按行
// ID 进入）。电脑条目没有行 ID（票 47：interactive 不是“认得”的标记），
// 面板不会出现这个按钮，这里再守一道。
function continueRow(): void {
  const row = actionRow.value
  if (row === null || row.known === null) return
  closeAction()
  emit('open', row.id)
}

function takeoverRow(): void {
  if (actionRow.value !== null) void resumeRow(actionRow.value, 'takeover')
}

function forkRow(): void {
  if (actionRow.value !== null) void resumeRow(actionRow.value, 'fork')
}

// onCreated 新对话创建成功：收起面板并进入新会话。
function onCreated(id: string): void {
  newOpen.value = false
  emit('open', id)
}

watch(tab, (next) => {
  if (next === 'chat' && folderState.value === 'idle') void loadFolderIndex()
})

watch(
  () => props.refreshToken ?? 0,
  () => {
    void reloadSessionsQuiet()
  },
)

onMounted(() => {
  void loadProxies()
  void loadSessions()
})
</script>

<template>
  <aside class="chat-sidebar" data-testid="chat-side">
    <!-- 标题栏：对话 / 全屏（支持才显示）/ 刷新 / 新对话。 -->
    <header class="chat-sidebar__head">
      <h1 class="chat-sidebar__title" data-testid="chat-sidebar-title">{{ t('chatSidebar.title') }}</h1>
      <div class="chat-sidebar__actions">
        <button
          v-if="fullscreenSupported"
          type="button"
          class="chat-sidebar__icon"
          :aria-label="t('chatSidebar.fullscreen')"
          :title="t('chatSidebar.fullscreen')"
          data-testid="chat-fullscreen"
          @click="toggleFullscreen"
        ><van-icon name="fullscreen" /></button>
        <button
          type="button"
          class="chat-sidebar__icon"
          :aria-label="t('chatSidebar.refresh')"
          :title="t('chatSidebar.refresh')"
          data-testid="chat-refresh"
          @click="refreshAll"
        ><van-icon name="replay" /></button>
        <van-button size="small" plain round type="primary" data-testid="chat-new-session" @click="newOpen = true">
          {{ t('chatSidebar.newConversation') }}
        </van-button>
      </div>
    </header>

    <!-- 分段切换：聊天 | 本机对话（两个来源不混）。 -->
    <div class="chat-sidebar__tabs" role="tablist">
      <button
        type="button"
        role="tab"
        class="chat-sidebar__tab"
        :class="{ 'chat-sidebar__tab--active': tab === 'chat' }"
        :aria-selected="tab === 'chat' ? 'true' : 'false'"
        data-testid="chat-tab-chat"
        @click="tab = 'chat'"
      >{{ t('chatSidebar.tabChat') }}</button>
      <button
        type="button"
        role="tab"
        class="chat-sidebar__tab"
        :class="{ 'chat-sidebar__tab--active': tab === 'local' }"
        :aria-selected="tab === 'local' ? 'true' : 'false'"
        data-testid="chat-tab-local"
        @click="tab = 'local'"
      >{{ t('chatSidebar.tabLocal') }}</button>
    </div>

    <!-- 第一层（票 52 修订）：助手列表——每台电脑/助手一行（名称、在线点、
         允许文件夹数、运行中数），离线也列出；点进去是该助手的会话树。 -->
    <div v-if="showAssistantList" class="chat-sidebar__agent-list" data-testid="chat-agent-list">
      <!-- 无助手：空态即引导（票 18 语义随迁）——去电脑上启动，或去接入码页。 -->
      <div v-if="noAgents" class="chat-sidebar__guide" data-testid="chat-agent-guide">
        <p class="chat-sidebar__guide-text">{{ t('agentPanel.noAgentGuide') }}</p>
        <van-button size="small" plain type="primary" data-testid="chat-agent-guide-access" @click="goAccess">
          {{ t('agentPanel.goAccess') }}
        </van-button>
      </div>
      <button
        v-for="proxy in (noAgents ? [] : agentList)"
        :key="proxy.agent_id"
        type="button"
        class="chat-agent-row"
        :data-agent-id="proxy.agent_id"
        data-testid="chat-agent-row"
        @click="emit('selectAgent', proxy.agent_id)"
      >
        <span
          class="chat-agent-row__dot"
          :class="{ 'chat-agent-row__dot--on': proxy.online === true }"
          :data-online="proxy.online === true ? 'true' : 'false'"
          data-testid="chat-agent-dot"
        ></span>
        <span class="chat-agent-row__main">
          <span class="chat-agent-row__name" data-testid="chat-agent-name">{{ proxyDisplayName(proxy) }}</span>
          <span class="chat-agent-row__meta">
            <span data-testid="chat-agent-folders">{{ t('agentPanel.folderCount', { n: folderOptions(proxy).length }) }}</span>
            <span class="chat-agent-row__sep" aria-hidden="true">·</span>
            <span data-testid="chat-agent-running">{{ t('agentPanel.runningSessions', { n: proxy.running_sessions ?? 0 }) }}</span>
          </span>
        </span>
        <van-icon name="arrow" class="chat-agent-row__arrow" />
      </button>
    </div>

    <!-- 第二层（票 52 修订）：返回行 + 助手名；在线助手给“停止全部”的
         安全出口。层级由路由的 agent 参数决定，返回只是去掉参数。 -->
    <div
      v-if="tab === 'chat' && level === 'assistant' && selectedProxy !== undefined"
      class="chat-sidebar__level"
      data-testid="chat-agent-header"
    >
      <button type="button" class="chat-sidebar__back" :aria-label="t('common.back')" data-testid="chat-agent-back" @click="emit('backAgents')">
        <van-icon name="arrow-left" />
      </button>
      <span class="chat-sidebar__agent-title" data-testid="chat-agent-title">{{ proxyDisplayName(selectedProxy) }}</span>
      <button
        v-if="selectedProxy.online === true"
        type="button"
        class="chat-sidebar__stopall"
        :disabled="stoppingAll"
        data-testid="chat-stop-all"
        @click="stopAll"
      >{{ t('agentPanel.stopAll') }}</button>
    </div>

    <!-- 离线/索引失败：第二层一行提示，不阻塞已有行（票 45）。 -->
    <p v-if="offlineHint" class="chat-sidebar__hint" data-testid="chat-agent-offline">{{ t('chatSidebar.foldersOffline') }}</p>

    <!-- 树：文件夹节点（默认折叠）；展开后是该目录的行，滚动到底取下一页。
         本机页签照常；聊天页签只在第二层出现。 -->
    <div v-if="showTree" class="chat-sidebar__tree" data-testid="chat-tree" @scroll="onTreeScroll">
      <van-loading v-if="sessionsState === 'loading'" class="chat-sidebar__loading" data-testid="chat-tree-loading" />
      <div v-else-if="sessionsState === 'error'" class="chat-sidebar__error" data-testid="chat-list-error">
        <p class="chat-sidebar__error-text">{{ t('common.loadFailed') }}</p>
        <van-button size="small" plain type="primary" data-testid="chat-list-retry" @click="loadSessions">
          {{ t('common.retry') }}
        </van-button>
      </div>
      <div v-else-if="visible.length === 0" class="chat-sidebar__empty" data-testid="chat-list-empty">
        {{ t('sessions.empty') }}
      </div>
      <div v-else class="chat-sidebar__folders">
        <section
          v-for="item in visible"
          :key="item.key"
          class="chat-folder"
          :data-folder="item.node.path"
          :data-expanded="isExpanded(item.node.path) ? 'true' : 'false'"
          :data-expandable="folderExpandable(item.node.path) ? 'true' : 'false'"
          data-testid="chat-folder"
        >
          <!-- 票 52：范围外的目录没有展开箭头（点它也不会发请求），行直接
               展示——那是本地已有的已知会话。 -->
          <button
            type="button"
            class="chat-folder__head"
            :data-expandable="folderExpandable(item.node.path) ? 'true' : 'false'"
            :style="{ paddingLeft: `${8 + item.depth * 16}px` }"
            :aria-expanded="isExpanded(item.node.path) ? 'true' : 'false'"
            data-testid="chat-folder-head"
            @click="toggleFolder(item.node.path)"
          >
            <van-icon
              v-if="folderExpandable(item.node.path)"
              :name="isExpanded(item.node.path) ? 'arrow-down' : 'arrow'"
              class="chat-folder__arrow"
              data-testid="chat-folder-arrow"
            />
            <span class="chat-folder__label" :title="item.node.path" data-testid="chat-folder-label">
              {{ item.node.label !== '' ? item.node.label : t('sessions.groupUnknown') }}
            </span>
            <!-- 会话数（评审）：首屏加载前不摆数字，加载后取服务端总数；
                 本机页签与兜底目录直接给已知行数。 -->
            <span
              v-if="folderBadge(item.node.path) !== null"
              class="chat-folder__count tabular"
              data-testid="chat-folder-count"
            >{{ folderBadge(item.node.path) }}</span>
          </button>
          <div v-if="isExpanded(item.node.path)" class="chat-folder__rows" data-testid="chat-folder-rows">
            <ChatSidebarRow
              v-for="row in rowsFor(item.node.path)"
              :key="row.key"
              :row="row"
              :current="row.kind === 'known' && row.id === props.currentId"
              :stopping="stoppingIds.has(row.id) || stoppedIds.has(row.id)"
              @open="openRow(row, item.node.path)"
              @stop="stopRow(row)"
            />
            <p v-if="folderLoading(item.node.path)" class="chat-folder__status" data-testid="chat-folder-loading">
              {{ t('chatSidebar.loadingMore') }}
            </p>
            <p
              v-else-if="folderLoaded(item.node.path) && rowsFor(item.node.path).length === 0 && !folderHasMore(item.node.path)"
              class="chat-folder__status"
            >{{ t('chatSidebar.folderEmpty') }}</p>
          </div>
        </section>
      </div>
    </div>

    <!-- 底部动作面板与新建面板。 -->
    <ChatActionPanel
      :row="actionRow"
      :busy="actionBusy"
      @continue="continueRow"
      @takeover="takeoverRow"
      @fork="forkRow"
      @close="closeAction"
    />
    <ChatNewConversationPanel :open="newOpen" :agents="onlineList" @close="newOpen = false" @created="onCreated" />
  </aside>
</template>

<style lang="scss" scoped>
// 侧栏：整列 flex，树区域内部滚动。桌面（≥900px）由工作台放在左栏；
// 窄屏占满整幅（票 45 的列表态）。
.chat-sidebar {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--surface);

  // 桌面（≥900px）：左栏固定约 300px，与右栏对话并排；窄屏占满整幅
  //（票 45 的列表态）。
  @media (min-width: 900px) {
    flex: 0 0 300px;
    width: 300px;
    border-right: 1px solid var(--border);
  }

  &__head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    padding: var(--sp-3);
    border-bottom: 1px solid var(--border);
  }

  &__title {
    flex: 1;
    min-width: 0;
    margin: 0;
    font-size: var(--fs-17);
    font-weight: 600;
    color: var(--ink-1);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__actions {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
  }

  // 图标按钮（全屏/刷新）：与 AppHeader 的圆形按钮同族。
  &__icon {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    height: 32px;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-2);
    font-size: 17px;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover {
      background: var(--surface-2);
      color: var(--ink-1);
    }
  }

  // 分段切换：安静的两段文字，选中项强调色 + 细底边。
  &__tabs {
    display: flex;
    gap: var(--sp-1);
    padding: 0 var(--sp-3);
    border-bottom: 1px solid var(--border);
  }

  &__tab {
    border: none;
    background: transparent;
    padding: var(--sp-2) var(--sp-2) calc(var(--sp-2) - 1px);
    font-size: var(--fs-13);
    color: var(--ink-3);
    cursor: pointer;
    border-bottom: 2px solid transparent;
    transition: color var(--dur) var(--ease), border-color var(--dur) var(--ease);

    &--active {
      color: var(--accent-strong);
      font-weight: 600;
      border-bottom-color: var(--accent);
    }
  }

  // 第一层：助手列表（票 52 修订）——整列可滚，行与行留缝。
  &__agent-list {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    padding: var(--sp-2) var(--sp-2) calc(60px + var(--sp-3));
  }

  // 第二层头部：返回 + 助手名 + 停止全部。
  &__level {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    padding: var(--sp-2) var(--sp-3);
    border-bottom: 1px solid var(--border);
  }

  &__back {
    display: flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: 30px;
    height: 30px;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-2);
    font-size: 16px;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover {
      background: var(--surface-2);
      color: var(--ink-1);
    }
  }

  &__agent-title {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__stopall {
    margin-left: auto;
    flex-shrink: 0;
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    background: transparent;
    color: var(--ink-3);
    font-size: var(--fs-11);
    padding: 2px var(--sp-2);
    cursor: pointer;

    &:hover:not(:disabled) {
      color: var(--danger);
      border-color: var(--danger);
    }

    &:disabled {
      opacity: 0.5;
      cursor: default;
    }
  }

  &__guide {
    padding: var(--sp-3);
    border-bottom: 1px solid var(--border);
  }

  &__guide-text {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  &__hint {
    margin: 0;
    padding: var(--sp-1) var(--sp-3);
    font-size: var(--fs-11);
    color: var(--ink-4);
    border-bottom: 1px solid var(--border);
  }

  &__tree {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: var(--sp-2) var(--sp-2) calc(60px + var(--sp-3));
  }

  &__loading {
    display: flex;
    justify-content: center;
    padding: var(--sp-6);
  }

  &__error {
    padding: var(--sp-4) var(--sp-3);
    text-align: center;
  }

  &__error-text {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  &__empty {
    padding: var(--sp-6) var(--sp-3);
    text-align: center;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }
}

// 助手列表行（票 52 修订，第一层）：在线点 + 名称 + 两个计数，整行可点。
.chat-agent-row {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  width: 100%;
  padding: var(--sp-2) var(--sp-3);
  border: 1px solid var(--border);
  border-radius: var(--radius-md);
  background: var(--surface);
  box-shadow: var(--shadow-xs);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--dur) var(--ease);

  &:hover {
    border-color: var(--accent);
  }

  &__dot {
    flex-shrink: 0;
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--ink-4);

    &--on {
      background: var(--success, #3a9d5d);
    }
  }

  &__main {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  &__name {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__meta {
    display: flex;
    align-items: baseline;
    gap: var(--sp-1);
    font-size: var(--fs-11);
    color: var(--ink-4);
    min-width: 0;
  }

  &__sep {
    color: var(--ink-4);
  }

  &__arrow {
    flex-shrink: 0;
    font-size: 12px;
    color: var(--ink-4);
  }
}

// 文件夹节点：组头一行（箭头 + 末段 + 计数），展开后是行列表。
.chat-folder {
  display: flex;
  flex-direction: column;
  gap: var(--sp-1);
  margin-bottom: var(--sp-2);

  &__head {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    width: 100%;
    padding: var(--sp-1);
    border: none;
    background: transparent;
    text-align: left;
    cursor: pointer;
    color: var(--ink-3);

    &:hover {
      color: var(--ink-1);
    }

    // 票 52：范围外的目录不是可展开节点（没有箭头、点击无动作）。
    &[data-expandable='false'] {
      cursor: default;
    }
  }

  &__arrow {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
  }

  &__label {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    letter-spacing: 0.06em;
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__count {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-variant-numeric: tabular-nums;
  }

  // 行容器（评审）：不再套一层滚动——整棵树是唯一的滚动容器，手机上
  // 滑到文件夹末尾能继续往下翻；分页续取挂在树的 scroll 上。
  &__rows {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
  }

  &__status {
    margin: 0;
    padding: var(--sp-1);
    font-size: var(--fs-11);
    color: var(--ink-4);
  }
}
</style>