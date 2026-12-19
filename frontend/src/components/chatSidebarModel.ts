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

// —— 票 55 修订：过路文件夹链并成一行（纯视图层变换，服务端数据不动）——

// MERGED_LABEL_MAX 合并行标签的最大长度：超过后头部以省略号收，末段完整
// 保留（末段才是分辨文件夹的名字）。
export const MERGED_LABEL_MAX = 64

// mergedFolderLabel 合并行的标签：各段用 ' / ' 连接；超长时头部截断，末段
// 始终完整可见（末段自己就超长时保末段尾部，仍以省略号起头）。
export function mergedFolderLabel(segments: readonly string[], max: number = MERGED_LABEL_MAX): string {
  const joined = segments.join(' / ')
  if (joined.length <= max) return joined
  const last = segments.at(-1) ?? ''
  if (last.length > max - 4) return `…${last.slice(-(max - 1))}`
  return `… / ${last}`
}

// pathSegments 展示用路径分段：同时接受 '/' 与 '\\'，丢掉空段（尾斜杠、
// 连续分隔符）。保留原始拼写与大小写——展示用原始路径，比较用归一键。
function pathSegments(path: string): string[] {
  return path.split(/[\\/]/).filter((segment) => segment !== '')
}

// isDriveSegment 前导盘符段（E: / C:）：对分辨目录没有帮助，只占宽度。
function isDriveSegment(segment: string): boolean {
  return /^[a-zA-Z]:$/.test(segment)
}

// withInheritedAncestors 把被省略的祖先段补进行标签（票 55 修订）：文件夹
// 索引只上报有自有会话的目录（count>0），过路目录在树里没有节点，子目录
// 会直接成为根、只显示末段——多个同名末段分不清。规则：
//   1. 边界 = 最近的真实祖先：树里最近的祖先节点，或最近的允许根（两者取
//      更深者）；没有边界时（根节点）边界视作“nothing”。
//   2. 省略段 = 边界与节点之间、节点末段之前的段；只改 label，拼成
//      'a / b / leaf'。超过 3 段只留最近两段 + 末段，前面以 '… / ' 收；
//      前导盘符段丢弃；超长走 mergedFolderLabel 的同一截断规则。
// path/count/children 与懒加载、范围外判定、展开状态用的身份都不动；全部
// 新对象，输入不被改动，路径按 normalizePath 对照。
export function withInheritedAncestors(
  nodes: readonly FolderNode[],
  roots: readonly string[] = [],
): FolderNode[] {
  const byKey = new Map<string, FolderNode>()
  const collect = (list: readonly FolderNode[]): void => {
    for (const node of list) {
      const key = normalizePath(node.path)
      if (!byKey.has(key)) byKey.set(key, node)
      collect(node.children)
    }
  }
  collect(nodes)
  const rootKeys = roots.map(normalizePath).filter((root) => root !== '')

  const relabel = (list: readonly FolderNode[]): FolderNode[] =>
    list.map((node) => {
      const key = normalizePath(node.path)
      const segments = pathSegments(node.path)
      if (segments.length === 0) return { ...node, children: relabel(node.children) }
      // 边界：树里最近的祖先节点与最近的允许根（可等于节点本身）取更深者。
      const parentKey = ancestorPaths(key).find((ancestor) => byKey.has(ancestor))
      const rootKey = rootKeys
        .filter((root) => pathInSubtree(key, root))
        .sort((a, b) => b.length - a.length)[0]
      const boundary =
        parentKey !== undefined && (rootKey === undefined || parentKey.length >= rootKey.length)
          ? parentKey
          : rootKey
      // 省略段：边界之后、末段之前的原始分段。没有边界（根）时边界是
      // “nothing”，整条路径除末段外都算省略——盘符随后丢掉。
      const from = boundary === undefined ? 0 : pathSegments(boundary).length
      const omitted = segments.slice(from, -1)
      const shown = omitted[0] !== undefined && isDriveSegment(omitted[0]) ? omitted.slice(1) : omitted
      const all = [...shown, segments.at(-1) ?? node.label]
      const label = mergedFolderLabel(all.length > 3 ? ['…', ...all.slice(-3)] : all)
      return { ...node, label, children: relabel(node.children) }
    })
  return relabel(nodes)
}

// indexOwnCounts 文件夹索引的“自有会话数”（归一目录键 → 计数）：折叠链的
// 判定材料——索引计数 > 0 的目录有自己的会话行，并进链尾会把它们藏掉，因
// 此不折。同一目录两种拼写的计数取大（宁可少折不藏行）；索引缺席的目录查
// 不到 → 0，视作过路候选。输入不被改动。
export function indexOwnCounts(index: readonly AgentFolder[]): Map<string, number> {
  const out = new Map<string, number>()
  for (const entry of index) {
    const key = normalizePath(entry.folder)
    out.set(key, Math.max(out.get(key) ?? 0, entry.count))
  }
  return out
}

// compactFolderTree 把“无自有会话且恰好一个子目录”的过路文件夹链并成一
// 行（票 55 修订）：合并节点的 path/键 = 链尾真实路径——懒加载、范围外判
// 定、展开状态与徽标都按链尾原样工作；count 取链尾，标签各段用 ' / ' 连
// 接（过长头部省略、末段保完整），children = 链尾的子目录（同样折过）。
// 有自有会话（已知行计数或索引计数 > 0）或子目录 ≥ 2 的目录不是过路，合
// 并到它为止。全部新对象，输入不被改动。
export function compactFolderTree(
  nodes: readonly FolderNode[],
  ownCounts: ReadonlyMap<string, number> = new Map(),
): FolderNode[] {
  // hasOwn 目录是否有自己的会话行：已知行计数（本页可见的行）与索引计数
  // （电脑上还有的记录）任一 > 0 都算——并进链尾会藏行的不折。
  const hasOwn = (node: FolderNode): boolean =>
    node.count !== 0 || (ownCounts.get(normalizePath(node.path)) ?? 0) !== 0
  const compact = (list: readonly FolderNode[]): FolderNode[] => {
    const out: FolderNode[] = []
    for (const node of list) {
      if (hasOwn(node) || node.children.length !== 1) {
        out.push({ ...node, children: compact(node.children) })
        continue
      }
      // 过路：沿唯一的子目录走下去，直到链尾（有会话、分叉或到底）。
      const labels = [node.label]
      let end = node.children[0]!
      while (!hasOwn(end) && end.children.length === 1) {
        labels.push(end.label)
        end = end.children[0]!
      }
      labels.push(end.label)
      out.push({
        path: end.path,
        label: mergedFolderLabel(labels),
        count: end.count,
        children: compact(end.children),
      })
    }
    return out
  }
  return compact(nodes)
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
// （多给一个“复制一份”动作）。票 55 的行解剖：active 只管活跃圆点（运行
// 中与等你确认都算活跃，票 55 审查 ④）、showKey 只在同名会话旁为真——
// 状态词/待处理数/助手名不再进侧栏行。
export interface SidebarRowView {
  key: string
  kind: 'known' | 'computer'
  id: string
  title: string
  summary: string
  shortKey: string
  showKey: boolean
  state: string
  active: boolean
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

// sessionRowTitle 会话行的标题（票 55，spec 决策 65）：有标题用标题，没有
// 用对话的第一句话（可续开扫描带回的摘要，仅当电脑上有同键记录时拿得到，
// 不为它发新请求），再没有叫“未命名对话”。项目名不再当侧栏行标题——同一
// 文件夹里的会话全叫项目名分不出谁是谁。
function sessionRowTitle(session: SessionSummary, firstMessage: string, t: Translate): string {
  if (session.title !== undefined && session.title !== '') return session.title
  if (firstMessage !== '') return firstMessage
  return t('agentPanel.untitledSession')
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
    title: sessionRowTitle(session, matched?.summary ?? '', t),
    summary: matched?.summary ?? '',
    shortKey: session.short_key,
    showKey: false, // 同名判定在 folderRows 里按文件夹整表补
    state,
    // 活跃（票 55 审查 ④）：running 与 waiting（等你确认）都给圆点；
    // waiting 的圆点在行组件里换警示色。
    active: state === 'running' || state === 'waiting',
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
    showKey: false, // 同名判定在 folderRows 里按文件夹整表补
    state: '',
    active: false,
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
//
// 票 55：短标识只在同名会话旁显示——文件夹内标题出现两次及以上的行
// showKey 置真（判据按文件夹整表数，渲染在 ChatSidebarRow）。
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
  const rows = [...knownRows, ...computerRows]
  const titleCounts = new Map<string, number>()
  for (const row of rows) titleCounts.set(row.title, (titleCounts.get(row.title) ?? 0) + 1)
  return rows.map((row) => ({ ...row, showKey: row.shortKey !== '' && (titleCounts.get(row.title) ?? 0) > 1 }))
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

// —— 票 55：助手行与递归渲染段 ——

// assistantSessionCount 助手行“N 个对话”的 N（票 55）：该助手名下已知的
// 远程对话数——会话列表首页现成的 token_name 字段对照助手名，不新增请求。
// 输入数组不被改动。
export function assistantSessionCount(sessions: readonly SessionSummary[], agentName: string): number {
  if (agentName === '') return 0
  return sessions.filter((session) => isRemoteSession(session) && (session.token_name ?? '') === agentName).length
}

// assistantActiveCount 助手行“M 个进行中”的活跃口径（票 55 审查 ④）：
// running 与 waiting（等你确认）都算进行中——只靠助手的 running_sessions
// 快照会漏掉等你确认的对话。与快照取大由组件负责（快照是权威总数，首页
// 分页可能只看到其中一部分）。
export function assistantActiveCount(sessions: readonly SessionSummary[], agentName: string): number {
  if (agentName === '') return 0
  return sessions.filter(
    (session) => isRemoteSession(session) && (session.token_name ?? '') === agentName &&
      (session.state === 'running' || session.state === 'waiting'),
  ).length
}

// —— 票 60：置顶组“打开着的对话”（GLOSSARY：running/waiting/idle 都算
//    ——空闲的也占着一个并发名额，直到被“结束”）——

// isOpenState 会话是否“打开着”（还占着进程与并发名额的三种状态）。
export function isOpenState(state: string): boolean {
  return state === 'running' || state === 'waiting' || state === 'idle'
}

// openConversationRows 置顶组的行视图：运行中/等你确认在前、空闲在后（活
// 跃的行最可能是用户要处理的），组内按最近活动倒序；行解剖与树的已知行
// 同源（knownRow：标题回退、活跃圆点、时间、cancellable），短标识的同名
// 判定按组整表补。matchedByKey 是目录分页里的电脑条目（键 = 会话键）：
// 与树同一做法按 session_key 匹配，没改名的网页对话仍能拿第一句话当标
// 题；拿不到就保持现状（不为它另发请求）。全部新数组/新对象，输入不被
// 改动。
export function openConversationRows(
  sessions: readonly SessionSummary[],
  now: Date,
  t: Translate,
  matchedByKey: ReadonlyMap<string, ResumableSession> = new Map(),
): SidebarRowView[] {
  const rankOf = (session: SessionSummary): number =>
    session.state === 'running' || session.state === 'waiting' ? 0 : 1
  const matchedOf = (session: SessionSummary): ResumableSession | undefined => {
    const key = session.session_key ?? ''
    return key === '' ? undefined : matchedByKey.get(key)
  }
  const rows = [...sessions]
    .sort((a, b) => rankOf(a) - rankOf(b) || byActivityDesc(a, b))
    .map((session) => knownRow(session, matchedOf(session), now, t))
  const titleCounts = new Map<string, number>()
  for (const row of rows) titleCounts.set(row.title, (titleCounts.get(row.title) ?? 0) + 1)
  return rows.map((row) => ({ ...row, showKey: row.shortKey !== '' && (titleCounts.get(row.title) ?? 0) > 1 }))
}

// SectionData 是装配渲染段时要注入的一份目录数据：badge 会话数（null =
// 首屏还没加载到，不摆数字）、rows 行视图、loading/loaded/hasMore 分页
// 状态、expandable 可展开（票 52：范围外的目录没有箭头也不取数）——由
// 组件（useChatSidebarTree）提供，模型不做 IO。
export interface SectionData {
  badge: number | null
  rows: SidebarRowView[]
  loading: boolean
  loaded: boolean
  hasMore: boolean
  expandable: boolean
}

// TreeSection 是递归渲染的一个文件夹段（票 55）：folder 行 +（展开时的）
// 会话行与子文件夹段。模板按“先会话后子文件夹”渲染：rows 在 children 之前。
export interface TreeSection {
  key: string
  node: FolderNode
  depth: number
  expanded: boolean
  expandable: boolean
  badge: number | null
  rows: SidebarRowView[]
  loading: boolean
  loaded: boolean
  hasMore: boolean
  children: TreeSection[]
}

// sectionTree 把文件夹树装配成渲染段（票 55）：展开状态决定 children 是否
// 装配（折叠的子目录不出现）；depth 供缩进与引导线；每段的数据由 resolve
// 注入。全部新对象，输入不被改动。
export function sectionTree(
  nodes: readonly FolderNode[],
  expanded: ReadonlySet<string>,
  depth: number,
  resolve: (path: string) => SectionData,
): TreeSection[] {
  const out: TreeSection[] = []
  for (const node of nodes) {
    const key = normalizePath(node.path)
    const data = resolve(node.path)
    // 票 52：不可展开（范围外/兜底）的目录视作已展开——它们没有可取的电
    // 脑记录，已知行直接展示；兜底节点（空路径，票 45 的“未知目录”）同
    // 样恒展开；其余按用户点击的折叠状态（默认全折叠）。
    const isOpen = !data.expandable || key === '' || expanded.has(key)
    out.push({
      key,
      node,
      depth,
      expanded: isOpen,
      expandable: data.expandable,
      badge: data.badge,
      rows: data.rows,
      loading: data.loading,
      loaded: data.loaded,
      hasMore: data.hasMore,
      children: isOpen ? sectionTree(node.children, expanded, depth + 1, resolve) : [],
    })
  }
  return out
}

// collectMorePaths 列出“展开中且还有余量”的目录（票 45 的滚动续页在递归
// 渲染下的等价物）：滚到底时对它们各取下一页。
export function collectMorePaths(sections: readonly TreeSection[]): string[] {
  const out: string[] = []
  const walk = (list: readonly TreeSection[]): void => {
    for (const section of list) {
      if (section.expanded && section.hasMore) out.push(section.node.path)
      if (section.expanded) walk(section.children)
    }
  }
  walk(sections)
  return out
}