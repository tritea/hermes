// 对话工作台的纯逻辑（remote-agent 票 08 + 票 15）：会话行的展示名、状态
// 徽标文案键、远程来源判定、按文件夹分组（票 13），以及分叉续开的目标代
// 理选取（票 15）。组件只渲染这里的结果，不掺判定分支；输入数组与对象全
// 程不被改动（不可变约定，单测钉住）。
import type { AgentProxy, SessionSummary } from '@/api/schema'
import { formatRelative } from '@/utils/format'

// sessionDisplayName 会话行展示名（与组头/提醒行同一优先级，spec 4.1）：
// display_name 是后端派生的展示名（标题优先，恒带），直接用它；旧服务端
// 缺键时本地兜底：title → 项目名 → 会话 ID。
export function sessionDisplayName(session: SessionSummary): string {
  if (session.display_name !== '') return session.display_name
  if (session.title !== undefined && session.title !== '') return session.title
  if (session.project_name === undefined || session.project_name === '') return session.id
  return session.project_name
}

// stateLabelKey 状态徽标的 i18n 键：状态是封闭词汇（running/waiting/idle/
// ended）；缺键或未知取值返回 null，调用方不渲染徽标（比渲染原始状态串
// 诚实）。
export function stateLabelKey(state: string | undefined): string | null {
  if (state === undefined) return null
  const keys: Record<string, string> = {
    running: 'sessions.stateRunning',
    waiting: 'sessions.stateWaiting',
    idle: 'sessions.stateIdle',
    ended: 'sessions.stateEnded',
  }
  return keys[state] ?? null
}

// isRemoteSession 远程来源判定（remote-agent 票 04，spec 3.11）：source=
// agent 才标“远程”；缺键（旧服务端）解析为 hook，不标。
export function isRemoteSession(session: SessionSummary): boolean {
  return session.source === 'agent'
}

// RelativeLabel 把相对时间取值拼成文案：formatRelative 只给单位键与数字，
// 双语由 i18n 层负责；超过 24 小时（或解析失败）用回退的绝对文本。t 由
// 调用方传入，本模块不持有 i18n 实例（与 format.ts 同一分工）。
export type Translate = (key: string, params?: Record<string, unknown>) => string

export function relativeLabel(iso: string, now: Date, t: Translate): string {
  const rel = formatRelative(iso, now)
  if (rel.unit === 'justNow') return t('time.justNow')
  if (rel.unit === 'minutes') return t('time.minutesAgo', { n: rel.count })
  if (rel.unit === 'hours') return t('time.hoursAgo', { n: rel.count })
  return rel.text
}

// sessionActivityISO 列表行活动时间的取值（ui 评审修复 3）：last_event_at
// 优先，null/缺键回退 created_at——服务端的 agent 链路目前不回填
// last_event_at（恒为 null），只认它列表行就永远没有时间；两者都缺（更旧
// 的服务端）返回空串，调用方不渲染时间。输入对象不改动。
export function sessionActivityISO(session: SessionSummary): string {
  if (session.last_event_at !== undefined && session.last_event_at !== null) return session.last_event_at
  return session.created_at ?? ''
}

// —— 会话列表层级化（票 13，spec 决策 19）：按文件夹（cwd）分组 ——
// 分组是纯前端投影：不新增请求、不改 REST 契约（列表视图的 cwd/token_name
// 已在字段里，读码确认过），组件只渲染这里的结果。

// SessionGroup 是会话列表的一个分组：key 是目录路径（分组与折叠的记忆键），
// label 是组头文案（路径末段/项目名），rows 是组内按最近活动倒序的会话。
export interface SessionGroup {
  key: string
  label: string
  rows: SessionSummary[]
}

// sessionGroupKey 分组键：cwd 优先（目录路径语义）；旧服务端缺 cwd 回退
// 项目名；都缺给空串（调用方用兜底文案渲染组头）。输入对象不改动。
export function sessionGroupKey(session: SessionSummary): string {
  if (session.cwd !== undefined && session.cwd !== '') return session.cwd
  if (session.project_name !== undefined && session.project_name !== '') return session.project_name
  return ''
}

// groupLabel 组头文案：目录路径取末段（Windows/Unix 分隔符都认；纯文件名
// 段之外的部分交给 title 提示完整路径——组件负责），项目名兜底时键本身就是
// 展示文案，空串返回空串（组头走 i18n 兜底）。
export function groupLabel(key: string): string {
  if (key === '') return ''
  const segments = key.split(/[\\/]/).filter((segment) => segment !== '')
  const last = segments.at(-1)
  return last === undefined ? key : last
}

// activityValue 活动时刻的毫秒值：sessionActivityISO 解析不出（或都缺）
// 返回 0——排序沉底，不参与“最新活动”竞争。
function activityValue(session: SessionSummary): number {
  const iso = sessionActivityISO(session)
  if (iso === '') return 0
  const parsed = Date.parse(iso)
  return Number.isNaN(parsed) ? 0 : parsed
}

// byActivityDesc 组内/组间共用的排序：最近活动倒序；并列按 id 字典序，
// 保证输出确定（输入顺序不参与，刷新不抖动）。
const byActivityDesc = (a: SessionSummary, b: SessionSummary): number =>
  activityValue(b) - activityValue(a) || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)

// groupSessions 按文件夹分组（票 13）：单次遍历装桶（桶序先按首次出现，
// 之后重排），组内与组间都按最近活动倒序（byActivityDesc）。全部新对象、
// 新数组：输入数组与对象不被改动（不可变约定）。
export function groupSessions(sessions: SessionSummary[]): SessionGroup[] {
  const buckets = new Map<string, SessionSummary[]>()
  for (const session of sessions) {
    const key = sessionGroupKey(session)
    const bucket = buckets.get(key)
    if (bucket === undefined) buckets.set(key, [session])
    else bucket.push(session)
  }
  const groups = [...buckets.entries()].map(([key, rows]) => ({
    key,
    label: groupLabel(key),
    rows: [...rows].sort(byActivityDesc),
  }))
  // 组间按组内最新活动倒序；并列按组键字典序，输出确定。
  const newestOf = (group: (typeof groups)[number]): number =>
    group.rows.length > 0 ? activityValue(group.rows[0]!) : 0
  return groups.sort((a, b) => newestOf(b) - newestOf(a) || (a.key < b.key ? -1 : a.key > b.key ? 1 : 0))
}

// —— 分叉续开的目标代理选取（票 15，spec 决策 21 / ADR-0014）——
// hook 会话行不带代理归属（上报 Token purpose=hooks），目标代理只能从代
// 理面板的在线代理里挑。这里只做纯判定：组件拿代理列表与会话目录调
// pickForkAgent，按结果渲染分叉卡的可点与否。

// pathInSubtree 目录子树判定（与代理侧 SameDir 的子树语义一致，spec 决
// 策 17）：分隔符归一后前缀按目录段匹配（'C:/worker' 不在 'C:/work' 内），
// Windows 路径大小写不敏感。任一端为空串返回 false（旧数据不做猜测）。
export function pathInSubtree(child: string, root: string): boolean {
  const normalize = (value: string): string =>
    value.replaceAll('\\', '/').replace(/\/+$/, '').toLowerCase()
  const leaf = normalize(child)
  const base = normalize(root)
  if (leaf === '' || base === '') return false
  return leaf === base || leaf.startsWith(`${base}/`)
}

// ForkTargetState 是分叉卡的可点判定：ready=有唯一目标代理可发；offline=
// 没有在线代理；ambiguous=在线代理不止一个且会话目录无法唯一命中白名单
// 子树（服务端会按白名单拒绝目录不符的续开，选错机器只会白报一次错，
// 不如如实禁用）。agentId 只在 ready 时非空。
export type ForkTargetState = 'ready' | 'offline' | 'ambiguous'

export interface ForkTarget {
  state: ForkTargetState
  agentId: string
}

// pickForkAgent 从代理面板数据里选分叉目标：无在线代理返回 offline；唯一
// 在线代理直接可用（目录是否在白名单交给服务端校验，它有权威清单与明确
// 的 409 语义）；多个在线代理时按会话目录的子树命中收窄，唯一命中入选，
// 命中不了或命中多个都返回 ambiguous。输入数组不被改动。
export function pickForkAgent(proxies: readonly AgentProxy[], cwd: string): ForkTarget {
  const online = proxies.filter((proxy) => proxy.online === true)
  if (online.length === 0) return { state: 'offline', agentId: '' }
  const matched =
    cwd === ''
      ? []
      : online.filter((proxy) => (proxy.folders ?? []).some((folder) => pathInSubtree(cwd, folder)))
  if (matched.length === 1) {
    const only = matched[0]!
    return { state: 'ready', agentId: only.agent_id }
  }
  if (matched.length === 0 && online.length === 1) {
    const only = online[0]!
    return { state: 'ready', agentId: only.agent_id }
  }
  return { state: 'ambiguous', agentId: '' }
}

// —— /sessions 钻取式入口（票 17，spec 决策 26）——
// 代理层级只承载代理托管的会话：L2 根目录行的会话数与 L3 下半的活跃会话
// 都按“cwd 子树内的 agent 会话”客户端过滤（列表字段已带 cwd/source，不新
// 增请求）；hook 会话属“本机会话”区（决策 19/22 路径），不混进代理层级。

// agentSessionsInSubtree 该子树内的代理托管会话：source=agent 且 cwd 在
// root 子树内（pathInSubtree，票 15）。cwd 缺失（旧服务端）不猜测——进不
// 了任何子树；root 为空串（未选根）返回空。全部新数组：输入数组与对象不
// 被改动（不可变约定）。
export function agentSessionsInSubtree(sessions: readonly SessionSummary[], root: string): SessionSummary[] {
  if (root === '') return []
  return sessions.filter((session) => isRemoteSession(session) && pathInSubtree(session.cwd ?? '', root))
}

// —— 会话区 UI 梳理（票 34，spec 决策 42）：代理显示名的整表判定 ——

// agentNamesInUse 列表里实际使用的代理归属名集合（去重、去空、只数代理
// 托管行）：单代理部署下每行重复同名是纯噪音，行内代理名只在“集合大小
// 多于一个”时才显示（组件据此整列省略）。判定是纯客户端投影：列表字段
// 已带 token_name/source，不新增请求；hook 会话没有代理归属，不参与。
// 全部新 Set：输入数组与对象不被改动（不可变约定）。
export function agentNamesInUse(sessions: readonly SessionSummary[]): Set<string> {
  const names = new Set<string>()
  for (const session of sessions) {
    if (!isRemoteSession(session)) continue
    if (session.token_name === undefined || session.token_name === '') continue
    names.add(session.token_name)
  }
  return names
}

// —— 双行血统：“已接管”标记（票 22，spec 决策 34）——

// takenOverSessionIDs 找出“已被接管”的 hooks 会话行（返回行 ID 集合）：
// 接管 hook 会话后 hooks 行与 agent 行并存（同一 session_key 两行，各自
// 演进——本机再跑该会话归 hooks 行，web 对话归 agent 行），工作台列表以
// agent 行为准呈现，hooks 行据此标“已接管”。判定是纯客户端投影：列表
// 字段已带 session_key/source（读码确认过），不新增请求；键缺失或空串
// （旧服务端/占位键）不参与判定。全部新 Set：输入数组与对象不被改动
// （不可变约定）。
export function takenOverSessionIDs(sessions: readonly SessionSummary[]): Set<string> {
  const agentKeys = new Set<string>()
  for (const session of sessions) {
    if (isRemoteSession(session) && session.session_key !== undefined && session.session_key !== '') {
      agentKeys.add(session.session_key)
    }
  }
  const takenOver = new Set<string>()
  for (const session of sessions) {
    if (!isRemoteSession(session) && session.session_key !== undefined && agentKeys.has(session.session_key)) {
      takenOver.add(session.id)
    }
  }
  return takenOver
}
