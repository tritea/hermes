// 聊天式侧栏的纯逻辑（remote-agent 票 45，spec 决策 51）：页签过滤、文件夹
// 成树（已知会话的目录 ∪ 文件夹索引，按路径嵌套、空目录不出现）、文件夹
// 里的行视图（已知行 + 仅电脑行、同键去重）与分页停点。组件只渲染这里的
// 结果；输入数组与对象全程不被改动（不可变约定，单测钉住）。
import type { AgentFolder, ResumableSession, SessionSummary } from '@/api/schema'
import { resumableTitle, resumableShortKey } from '@/components/agentPanelModel'
import {
  groupLabel,
  isRemoteSession,
  pathInSubtree,
  relativeLabel,
  sessionActivityISO,
  sessionDisplayName,
  stateLabelKey,
  type Translate,
} from '@/components/chatWorkspaceModel'
import { formatDate } from '@/utils/format'

// SidebarTab 是侧栏的两个页签：聊天（远程来源）与本机对话（hook 来源）。
// 两者不混在一起（票 45 设计）。
export type SidebarTab = 'chat' | 'local'

// normalizePath 目录比较键：分隔符归一到 '/'、去尾斜杠、大小写不敏感
// （Windows 路径语义，与 chatWorkspaceModel.pathInSubtree 同一口径）。
// 展示与请求仍用原始路径。
export function normalizePath(path: string): string {
  return path.replaceAll('\\', '/').replace(/\/+$/, '').toLowerCase()
}

// sessionFolder 会话归属目录：cwd 缺省回退空串（兜底组，组头文案由组件
// 用 i18n 补）。
export function sessionFolder(session: SessionSummary): string {
  return session.cwd ?? ''
}

// sessionsForTab 页签过滤：聊天=远程来源（source=agent）；本机对话=其余
// （hook 与旧服务端缺键）。全部新数组，输入不改动。
export function sessionsForTab(sessions: readonly SessionSummary[], tab: SidebarTab): SessionSummary[] {
  return sessions.filter((session) => (tab === 'chat' ? isRemoteSession(session) : !isRemoteSession(session)))
}

// assistantSessions 聊天页签的已知行按选中助手过滤（票 52）：token_name 是
// 会话的助手归属，与工作台按 token 名对照同一把尺子。tokenName 为空（旧
// 服务端缺键/没有助手上下文）不过滤——无法区分就不做猜测。全部新数组，
// 输入不被改动。
export function assistantSessions(
  sessions: readonly SessionSummary[],
  tokenName: string,
): SessionSummary[] {
  if (tokenName === '') return [...sessions]
  return sessions.filter((session) => (session.token_name ?? '') === tokenName)
}

// folderCoveredBy 目录是否落在任一允许根的子村里（票 52）：与 pathInSubtree
// 同一判定（Windows 大小写不敏感、分隔符归一、前缀按目录段收口）。允许
// 列表为空返回 false——没有能够执行的助手就不取数。
export function folderCoveredBy(folders: readonly string[], path: string): boolean {
  return folders.some((root) => pathInSubtree(path, root))
}

// folderEntries 合并文件夹索引与已知会话的目录（票 45）：目录 = 索引里的
// 目录 ∪ 本页已知会话的目录；同一目录两种拼写（大小写/分隔符）只算一次，
// 保留首次出现的原样路径。
//
// 计数只数“本页已知行”，不抄索引计数（评审）：索引用的是电脑上的全部
// 记录（hook 会话也在内），聊天页签只渲染远程行——抄过来会出现“文件夹写着
// 7、展开只有 2”。聊天页签的徽标改用该目录首屏加载后的服务端 total（组件
// 负责），模型给的这个 count 只在“本机对话”页签直接展示（那一页的行本来
// 就是全量已知行，不会再变）。输出按归一路径排序。
export function folderEntries(
  index: readonly AgentFolder[],
  sessions: readonly SessionSummary[],
): AgentFolder[] {
  const byKey = new Map<string, AgentFolder>()
  // 索引先建目录（计数从 0 起，只表示“这个目录要出现”）。
  for (const entry of index) {
    const key = normalizePath(entry.folder)
    if (!byKey.has(key)) byKey.set(key, { folder: entry.folder, count: 0 })
  }
  for (const session of sessions) {
    const path = sessionFolder(session)
    if (path === '') continue // 无目录的会话进兜底组，不进树
    const key = normalizePath(path)
    const previous = byKey.get(key)
    byKey.set(key, {
      folder: previous?.folder ?? path,
      count: (previous?.count ?? 0) + 1,
    })
  }
  return [...byKey.entries()]
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([, entry]) => ({ ...entry }))
}

// FolderNode 是树节点：path 完整路径（title 与请求用）、label 末段展示、
// count 会话数、children 嵌套的子目录（只有祖先也在树里的目录才嵌套）。
export interface FolderNode {
  path: string
  label: string
  count: number
  children: FolderNode[]
}

// ancestorPaths 列出归一路径的全部祖先（由近到远）：'/x/hermes/sub' →
// ['/x/hermes', '/x']。用于找“最近的已在树里的祖先”。
function ancestorPaths(normalized: string): string[] {
  const out: string[] = []
  let at = normalized
  while (true) {
    const cut = at.lastIndexOf('/')
    if (cut <= 0) break
    at = at.slice(0, cut)
    out.push(at)
  }
  return out
}

// folderTree 把扁平目录列表按路径嵌套成树（票 45）：一条路径的祖先也在
// 列表里时挂到那个祖先下，否则成根节点。按归一路径排序保证父子先于子后
// 插入、兄弟次序确定；全部新对象。
export function folderTree(entries: readonly AgentFolder[]): FolderNode[] {
  const nodes = new Map<string, FolderNode>()
  const roots: FolderNode[] = []
  const ordered = [...entries].sort((a, b) => {
    const ka = normalizePath(a.folder)
    const kb = normalizePath(b.folder)
    return ka < kb ? -1 : ka > kb ? 1 : 0
  })
  for (const entry of ordered) {
    const key = normalizePath(entry.folder)
    if (nodes.has(key)) continue // 同一目录的重复拼写：首次出现者保留
    const node: FolderNode = { path: entry.folder, label: groupLabel(entry.folder), count: entry.count, children: [] }
    nodes.set(key, node)
    const parentKey = ancestorPaths(key).find((ancestor) => nodes.has(ancestor))
    if (parentKey === undefined) roots.push(node)
    else nodes.get(parentKey)!.children.push(node)
  }
  return roots
}

// VisibleFolder 是扁平化后的一行文件夹（缩进由 depth 决定）：只展开已
// 展开节点的子目录——折叠的文件夹不渲染子节点，天然支持“默认折叠”。
export interface VisibleFolder {
  key: string
  node: FolderNode
  depth: number
}

// visibleFolders 按展开状态把树扁平成渲染序列（票 45）：祖先折叠时子节点
// 不出现；深度供模板缩进，不递归渲染子树。全部新数组。
export function visibleFolders(
  nodes: readonly FolderNode[],
  expanded: ReadonlySet<string>,
): VisibleFolder[] {
  const out: VisibleFolder[] = []
  const walk = (list: readonly FolderNode[], depth: number): void => {
    for (const node of list) {
      const key = normalizePath(node.path)
      out.push({ key, node, depth })
      if (expanded.has(key)) walk(node.children, depth + 1)
    }
  }
  walk(nodes, 0)
  return out
}

// hookSessionKeys 已加载的 hooks 会话键（source ≠ agent，去空）：聊天页签
// 的兜底过滤用（票 47）——可续开扫描会把 hook 会话的 transcript 也列出来
// （服务端升级前），这些条目归“本机对话”，不该在聊天页签冒充可接管的历史
// （点进去也没有可进入的会话行）。输入数组不被改动。
export function hookSessionKeys(sessions: readonly SessionSummary[]): Set<string> {
  const keys = new Set<string>()
  for (const session of sessions) {
    if (isRemoteSession(session)) continue
    if (session.session_key !== undefined && session.session_key !== '') keys.add(session.session_key)
  }
  return keys
}

// knownSessionKeys 已知远程会话的会话键集合（去空）：用于把“电脑上还有
// 记录”的已知行识别出来（可“继续对话”也可“复制一份”），以及同键去重。
export function knownSessionKeys(sessions: readonly SessionSummary[]): Set<string> {
  const keys = new Set<string>()
  for (const session of sessions) {
    if (session.session_key !== undefined && session.session_key !== '') keys.add(session.session_key)
  }
  return keys
}

// SidebarRowView 是一行会话的展示视图：把判定与文案一次拼好，模板只渲染。
// kind=known 是 Hermes 已知的会话行（点开继续）；kind=computer 是只在电脑
// 上有记录的对话（点开接管/复制）。onComputer 标记已知行在电脑上仍有记录
// （多给一个“复制一份”动作）。
export interface SidebarRowView {
  key: string
  kind: 'known' | 'computer'
  id: string
  title: string
  summary: string
  shortKey: string
  state: string
  stateKey: string | null
  pending: number
  remote: boolean
  onlyComputer: boolean
  onComputer: boolean
  cancellable: boolean
  time: string
  timeTitle: string
  known: SessionSummary | null
  resumable: ResumableSession | null
}

// activityValue 活动时刻毫秒值：解析不出（或都缺）返回 0，排序沉底。
function activityValue(session: SessionSummary): number {
  const iso = sessionActivityISO(session)
  if (iso === '') return 0
  const parsed = Date.parse(iso)
  return Number.isNaN(parsed) ? 0 : parsed
}

// byActivityDesc 组内排序：最近活动倒序，并列按 id 字典序（输出确定）。
function byActivityDesc(a: SessionSummary, b: SessionSummary): number {
  return activityValue(b) - activityValue(a) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)
}

// byCreatedDesc 电脑条目排序：最近创建的在前，并列按会话 ID（输出确定）。
function byCreatedDesc(a: ResumableSession, b: ResumableSession): number {
  const ta = Date.parse(a.created_at ?? '')
  const tb = Date.parse(b.created_at ?? '')
  const va = Number.isNaN(ta) ? 0 : ta
  const vb = Number.isNaN(tb) ? 0 : tb
  return vb - va || (a.session_id < b.session_id ? -1 : a.session_id > b.session_id ? 1 : 0)
}

// timeParts 时间取值：空串不渲染；悬停给绝对时刻（与既有列表行同一契约）。
function timeParts(iso: string, now: Date, t: Translate): { time: string; timeTitle: string } {
  if (iso === '') return { time: '', timeTitle: '' }
  return { time: relativeLabel(iso, now, t), timeTitle: formatDate(iso) }
}

// knownRow 已知会话行的视图。
function knownRow(session: SessionSummary, matched: ResumableSession | undefined, now: Date, t: Translate): SidebarRowView {
  const state = session.state ?? 'idle'
  const iso = sessionActivityISO(session)
  const { time, timeTitle } = timeParts(iso, now, t)
  return {
    key: `known-${session.id}`,
    kind: 'known',
    id: session.id,
    title: sessionDisplayName(session),
    summary: matched?.summary ?? '',
    shortKey: session.short_key,
    state,
    stateKey: stateLabelKey(session.state),
    pending: session.pending_requests ?? 0,
    remote: isRemoteSession(session),
    onlyComputer: false,
    onComputer: matched !== undefined,
    // 行级停止（票 32 语义随迁）：活动（running/waiting）的远程行才有止损键。
    cancellable: isRemoteSession(session) && (state === 'running' || state === 'waiting'),
    time,
    timeTitle,
    known: session,
    resumable: matched ?? null,
  }
}

// computerRow 只在电脑上有记录的行（票 45）。票 47 纠正语义：interactive
// 是“终端交互会话”（true=不是代理托管、续开要分叉），不是“Hermes 认得
// 它”。电脑条目没有 Hermes 会话行 ID（进入对话只能按行 ID 找），所以动作
// 只有接管/复制——无论 interactive 取什么值都标“仅电脑”，不存在“继续”。
function computerRow(item: ResumableSession, now: Date, t: Translate): SidebarRowView {
  const { time, timeTitle } = timeParts(item.created_at ?? '', now, t)
  return {
    key: `computer-${item.session_id}`,
    kind: 'computer',
    id: item.session_id,
    title: resumableTitle(item, t),
    summary: item.summary ?? '',
    shortKey: resumableShortKey(item.session_id),
    state: '',
    stateKey: null,
    pending: 0,
    remote: true,
    onlyComputer: true,
    onComputer: false,
    cancellable: false,
    time,
    timeTitle,
    known: null,
    resumable: item,
  }
}

// folderRows 合成一个文件夹的行（票 45）：已知行按活动倒序在前；只在电脑
// 上有记录的条目按时间倒序在后。同一会话键同时出现在两处时只显示一条
// （去重到已知行，并挂上电脑上的那条以便“复制一份”）。
//
// hiddenKeys 是已加载 hooks 会话的会话键（票 47 兜底）：命中的电脑条目
// 直接不参与（服务端升级前扫描会把 hook transcript 混进来）。只影响电脑
// 条目，已知行照常。
export function folderRows(
  known: readonly SessionSummary[],
  page: readonly ResumableSession[],
  now: Date,
  t: Translate,
  hiddenKeys: ReadonlySet<string> = new Set(),
): SidebarRowView[] {
  const visible = page.filter((item) => !hiddenKeys.has(item.session_id))
  const byKey = new Map<string, ResumableSession>()
  for (const item of visible) byKey.set(item.session_id, item)
  const matched = new Set<string>()
  const knownRows = [...known].sort(byActivityDesc).map((session) => {
    const key = session.session_key ?? ''
    const item = key === '' ? undefined : byKey.get(key)
    if (item !== undefined) matched.add(item.session_id)
    return knownRow(session, item, now, t)
  })
  const computerRows = visible
    .filter((item) => !matched.has(item.session_id))
    .sort(byCreatedDesc)
    .map((item) => computerRow(item, now, t))
  return [...knownRows, ...computerRows]
}

// pageHasMore 分页停点（票 45）：offset + 本页条数 >= total 即到底。
export function pageHasMore(page: { offset: number; items: readonly unknown[]; total: number }): boolean {
  return page.offset + page.items.length < page.total
}

// nextOffset 下一页的偏移：按本页条数推进（服务端回话的 offset/limit 不可
// 依赖时仍能前进；正常每页 50 条）。
export function nextOffset(page: { offset: number; items: readonly unknown[] }): number {
  return page.offset + page.items.length
}