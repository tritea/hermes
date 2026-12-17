<script setup lang="ts">
// 对话工作台（remote-agent 票 08 + 票 15；票 45 起侧栏即聊天工具的唯一
// 列表）：桌面（≥900px）双栏——左栏是聊天侧栏（ChatSidebar：页签、助手
// 条、文件夹树、懒加载、动作面板），右栏是全高聊天主区（messenger 气泡
// + 贴底跟随 + 流式气泡，见 SessionChatPanel）；窄屏单栏两态（/chat 是
// 侧栏占满，/chat/:id 只显示对话，返回键回 /chat）。
//
// 票 45 的关键修复：页内不再有任何层级状态（原 /sessions 钻取 L1/L2/L3 与
// 窄屏“隐藏列表头”逻辑整体移除），列表与对话只由路由决定——从对话返回
// 永远是“重新渲染的完整侧栏”，不会出现只剩半截的列表页。
//
// 会话详情只在选中时拉一次 getClaudeSession——面板需要 running/ended。
// 会话界面统一（票 15）：所有会话渲染同一面板。票 48 A 起 hook 来源的
// 对话（source≠agent）是只读的：消息区照常，composer 换成一句说明 +
// “在电脑上继续”（走接管：确认 → 签名/配对检查 → 原地续开）；没有输入、
// 发送、停止与审批动作。目标助手从助手面板的在线项里选（pickForkAgent）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showConfirmDialog, showToast } from 'vant'
import { ApiError } from '@/api/client'
import { getClaudeSession, listAgentProxies, resumeAgentSession } from '@/api/endpoints'
import { requestSummarySchema } from '@/api/schema'
import type { AgentProxy, SessionDetail, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import AppHeader from '@/components/AppHeader.vue'
import ChatSidebar from '@/components/ChatSidebar.vue'
import EmptyState from '@/components/EmptyState.vue'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { pickForkAgent, sessionDisplayName, stateLabelKey } from '@/components/chatWorkspaceModel'
import { rejectionOf, rejectionReasonKey } from '@/components/agentRejections'
import { resumeTargetId } from '@/components/agentPanelModel'
import { commandAuth, findProxyByTokenName, proxySigningStateOf, UNSIGNED_STATE } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_RESUME } from '@/security/signing'
import { useRealtimeStore } from '@/stores/realtime'

// WIDE_QUERY 桌面双栏断点：≥900px 双栏，窄屏单栏两态（票 45）。
const WIDE_QUERY = '(min-width: 900px)'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
// 实时事件是工作台状态保真的唯一通道（ui 评审修复 5①）：服务端不发
// session.updated，会话状态的 running→idle 迁移只能靠轮次信号重拉详情；
// 侧栏的列表徽标也靠同一信号静默重拉（refreshToken 计数）。
const realtime = useRealtimeStore()

const sessionID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))

// agentID 侧栏选中的助手（票 52 修订）：层级放在路由的 agent 查询参数里
// ——刷新、深链、系统返回键都对得上；组件内不存“第几层”的状态。
const agentID = computed(() => (typeof route.query.agent === 'string' ? route.query.agent : ''))

// openAgent 进入某助手的会话树（第二层）：在当前位置加 agent 参数（push，
// 系统返回键因此回到第一层）。
function openAgent(id: string): void {
  if (id === '') return
  void router.push({ query: { ...route.query, agent: id } })
}

// backAgents 回到助手列表：去掉 agent 参数（replace——应用内返回不与浏览器
// 历史叠加）。
function backAgents(): void {
  const rest = { ...route.query }
  delete rest.agent
  void router.replace({ query: rest })
}

// —— 窄屏抽屉（票 53）：同一个 ChatSidebar 从左侧滑出 ----------------
// 首次打开才挂载，之后关闭只隐藏（v-show）：侧栏自己的已加载状态与模块级
// 缓存原样复用，第二次打开不重复请求。
const sidebarMounted = ref(false)
const sidebarOpen = ref(false)
// drawerPushed 抽屉打开时压入的历史条目：系统返回键先关抽屉（popstate），
// 不直接离开对话；手动关闭时把这层历史消费掉，URL 不变。
let drawerPushed = false

function openDrawer(): void {
  sidebarMounted.value = true
  sidebarOpen.value = true
  if (drawerPushed) return
  window.history.pushState({ ...(window.history.state ?? {}), chatDrawer: true }, '')
  drawerPushed = true
}

function closeDrawer(mode: 'manual' | 'select' = 'manual'): void {
  sidebarOpen.value = false
  if (mode === 'manual' && drawerPushed) {
    drawerPushed = false
    window.history.back()
    return
  }
  // 选会话离开时保留那份历史条目（马上要 push 新会话），不做 back——
  // 避免异步 popstate 与新导航打架。
  drawerPushed = false
}

function toggleDrawer(): void {
  if (sidebarOpen.value) closeDrawer('manual')
  else openDrawer()
}

// onDrawerOpen 抽屉里选中一条对话：先关抽屉再切会话。
function onDrawerOpen(id: string): void {
  closeDrawer('select')
  openConversation(id)
}

// onPopState 系统返回键：抽屉开着就先关抽屉，留在当前对话。
function onPopState(): void {
  if (!sidebarOpen.value) return
  drawerPushed = false
  sidebarOpen.value = false
}

// listVersion 侧栏列表的刷新计数：本会话的轮次信号到达时 +1，侧栏据此
// 静默重拉第一页（票 45；面板详情走 refreshSessionQuiet）。
const listVersion = ref(0)

// session 选中会话的详情：对话面板按它取 running/ended 与来源；404 表示
// 未知或不属于当前用户（api.md 第 2 节），普通失败给可重试错误态。
const session = ref<SessionDetail | null>(null)
const sessionMissing = ref(false)
const sessionLoadFailed = ref(false)

// isWide 由 matchMedia 驱动；不可用的环境（旧内核/测试桩缺失）按窄屏收。
const isWide = ref(false)
let wideList: MediaQueryList | null = null

function onMediaChange(): void {
  if (wideList !== null) isWide.value = wideList.matches
}

function onList(list: MediaQueryList): void {
  if (typeof list.addEventListener === 'function') list.addEventListener('change', onMediaChange)
  else if (typeof list.addListener === 'function') list.addListener(onMediaChange)
}

function offList(list: MediaQueryList): void {
  if (typeof list.removeEventListener === 'function') list.removeEventListener('change', onMediaChange)
  else if (typeof list.removeListener === 'function') list.removeListener(onMediaChange)
}

function watchMedia(): void {
  if (typeof window.matchMedia !== 'function') return
  wideList = window.matchMedia(WIDE_QUERY)
  onMediaChange()
  onList(wideList)
}

function unwatchMedia(): void {
  if (wideList !== null) offList(wideList)
  wideList = null
}

// 双栏/两态的显示条件：桌面两栏都在；窄屏按是否选中会话二选一。
const showSide = computed(() => isWide.value || sessionID.value === '')
const showMain = computed(() => isWide.value || sessionID.value !== '')

// chatReady 不再按来源 gate（票 15，spec 决策 21）：所有会话渲染同一面
// 板；hook 会话的 composer 形态由 isAgentSession 分流——代理会话走缺省
// 输入区，hook 会话换分叉续开卡。
const chatReady = computed(() => session.value !== null && !sessionMissing.value)

// isAgentSession 代理托管会话判定：composer 形态与顶部说明行的开关。
const isAgentSession = computed(() => session.value?.source === 'agent')

// —— 分叉续开（票 15，spec 决策 21 / ADR-0014）——
// hook 会话的“接着聊”只有分叉一条路：目标代理从代理面板挑（hook 行不
// 带代理归属），fork=true 服务端按会话键分叉出新代理托管行。proxies 是
// 代理面板的快照：只在选中非代理会话时拉取（代理会话用不到它）；404
// （旧服务端没有代理通道）与失败都按 null 收——分叉卡禁用，布局不打断。
const proxies = ref<AgentProxy[] | null>(null)

async function loadProxies(): Promise<void> {
  try {
    proxies.value = await listAgentProxies()
  } catch {
    proxies.value = null
  }
}

// forkTarget 分叉目标的纯判定：会话键缺（旧服务端没暴露 session_key）与
// 目录无法唯一命中一样按目标不明收——不出猜测性请求，服务端的 409 留给
// 真实在线/白名单错误。
const forkTarget = computed(() => {
  const detail = session.value
  if (detail === null || isAgentSession.value) return { state: 'offline' as const, agentId: '' }
  if (detail.session_key === undefined || detail.session_key === '') return { state: 'ambiguous' as const, agentId: '' }
  return pickForkAgent(proxies.value ?? [], detail.cwd ?? '')
})

// signingState 是当前会话所在助手的签名要求（票 24）：消息面板据它禁用
// 发送/提示配对；会话列表里没有 agent_id，按 token 名对照助手面板。
const signingState = ref<ProxySigningState>(UNSIGNED_STATE)

async function refreshSigningState(): Promise<void> {
  const detail = session.value
  if (detail === null) {
    signingState.value = UNSIGNED_STATE
    return
  }
  const proxy = findProxyByTokenName(proxies.value ?? [], detail.token_name)
  signingState.value = await proxySigningStateOf(proxy)
}

// sessionPaused 当前会话所在远程助手是否在本机暂停（票 27）：面板据此
// 显示提示条并禁用发送（查看历史、拒绝、停止不受限）。
const sessionPaused = computed(() => {
  const detail = session.value
  if (detail === null) return false
  const proxy = findProxyByTokenName(proxies.value ?? [], detail.token_name ?? '')
  return proxy?.paused === true
})

// agentOffline 当前会话所在远程助手是否离线（票 32 追加）：ended 的远程
// 会话不再禁输入——离线时面板给“上线后自动继续”的提示，在线时静默（发
// 送即透明续开）。代理快照缺失（旧服务端/加载失败/对照不上）按离线收：
// 无法确认在线就不做乐观假设；在线状态由代理面板轮询与详情静默刷新收敛。
const agentOffline = computed(() => {
  const detail = session.value
  if (detail === null) return false
  const proxy = findProxyByTokenName(proxies.value ?? [], detail.token_name ?? '')
  return proxy?.online !== true
})

// takingOver 接管请求在途：按钮转加载态并禁用，防重复提交（与发送的
// sending 门同一风格）。
const takingOver = ref(false)

// continueOnComputer 在电脑上继续（票 48 A）：hook 来源的只读详情唯一的
// 动作，走既有接管流程——确认弹窗（并发写风险）→ 签名/配对检查 →
// mode=takeover 原地续开（单线历史）→ replace 到接管目标行（服务端建的
// 新行，键=源会话键）。目标助手按会话目录从在线项里选（pickForkAgent）。
// 失败 toast 服务端消息（离线/白名单外都是它的权威语义），停在原会话可
// 重试；取消不发请求。
async function continueOnComputer(): Promise<void> {
  const target = forkTarget.value
  const detail = session.value
  if (target.state !== 'ready' || target.agentId === '' || detail === null || takingOver.value) return
  try {
    await showConfirmDialog({
      title: t('agentPanel.takeoverTitle'),
      message: t('agentPanel.takeoverWarn'),
      confirmButtonText: t('agentPanel.takeoverConfirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消：弹窗 reject，什么都不做
  }
  const proxy = (proxies.value ?? []).find((item) => item.agent_id === target.agentId)
  const signing = await proxySigningStateOf(proxy)
  if (signing.blocked) {
    showToast(t(signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing'))
    return
  }
  takingOver.value = true
  try {
    const folder = detail.cwd ?? ''
    const sessionKey = detail.session_key ?? ''
    const auth = await commandAuth(signing, SIGN_ACTION_RESUME, { cwd: folder, fork: false, session_id: sessionKey })
    const created = await resumeAgentSession({
      agent_id: target.agentId,
      session_id: sessionKey,
      folder,
      mode: 'takeover',
      auth,
    })
    await router.replace(`/chat/${resumeTargetId(created.claude_session_id, sessionID.value)}`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.resumeFailed'))
  } finally {
    takingOver.value = false
  }
}

// 选中会话时拉代理面板快照（接管目标与签名判定的数据源）；未选中时不拉。
// 详情静默刷新（轮次信号）到达时同样重拉——在线状态跟着收敛。
watch(
  () => [sessionID.value, session.value?.source, session.value?.state] as const,
  () => {
    if (sessionID.value === '' || session.value === null) return
    // 接管目标与签名判定都需要代理面板快照（票 15 / 票 24 / 票 48）。
    void loadProxies().then(refreshSigningState)
  },
)

// pendingPerms 是对话面板上报的本会话 pending 权限数（remote-agent 票 09，
// spec 决策 13）：> 0 时头部徽标显示“等待审批”——等待审批是用户必须
// 行动的状态，优先级高于“进行中”。面板卸载/切换会话时面板自己会上报 0。
const pendingPerms = ref(0)

function onPendingChange(count: number): void {
  pendingPerms.value = count
}

// mainStateKey 主区头部徽标的文案键（ui 评审修复 4 + 票 09）：pending
// 权限优先于会话状态（等待审批 > 进行中 > 其余）；封闭词汇内才给
// （running/waiting/idle/ended），未知或未选会话不给徽标。
const mainStateKey = computed(() => {
  if (session.value === null) return null
  if (pendingPerms.value > 0) return 'sessions.chatAwaitingApproval'
  return stateLabelKey(session.value.state)
})

// mainStateClass 徽标着色键：等待审批走 warning 色（与 waiting 同款），
// 其余跟会话状态。
const mainStateClass = computed(() => {
  if (session.value === null) return ''
  if (pendingPerms.value > 0) return 'waiting'
  return session.value.state
})

// mainTitle 主区标题（ui 评审修复 4，票 34 降级）：只留展示名（展示名
// title 优先）——短编号是次要标识，不再与标题同级，挪到头部 meta 小字
// （mainShortKey）；未选会话时用列表页标题。
const mainTitle = computed(() => {
  const detail = session.value
  if (sessionID.value === '' || detail === null) return t('sessions.title')
  return sessionDisplayName(detail)
})

// mainShortKey 头部 meta 小字的短编号（票 34）：缺省（旧服务端/未选会话）
// 不渲染。
const mainShortKey = computed(() => (sessionID.value === '' ? '' : (session.value?.short_key ?? '')))

// loadSession 拉选中会话的详情：切会话先回未加载态（旧详情不能串给新会话）。
// pending 徽标一并归零：新面板挂载后会按自己的拉取结果重新上报。
async function loadSession(): Promise<void> {
  session.value = null
  sessionMissing.value = false
  sessionLoadFailed.value = false
  pendingPerms.value = 0
  if (sessionID.value === '') return
  try {
    session.value = await getClaudeSession(sessionID.value)
    await refreshSigningState()
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) {
      sessionMissing.value = true
      return
    }
    sessionLoadFailed.value = true
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// openConversation 侧栏点开一条对话（含续开/接管后的新行 ID）：同会话不
// 重复导航；路由参数驱动，组件按 sessionID 响应。
function openConversation(id: string): void {
  if (id === '' || id === sessionID.value) return
  void router.push(`/chat/${id}`)
}

// isTurnFinishedNotice 一轮结束提醒（ticket 09）：载荷 kind=turn_finished。
// 列表态没有本会话可对照，只按事件类型认（评审）。
function isTurnFinishedNotice(ev: StreamEvent): boolean {
  if (ev.type !== StreamEventType.NoticeCreated) return false
  if (ev.payload === null || typeof ev.payload !== 'object') return false
  return (ev.payload as Record<string, unknown>).kind === 'turn_finished'
}

// isListTurnSignal 列表态（/chat）下值得重拉侧栏的轮次信号：新消息落库或
// 一轮结束（会话状态/提醒数变了）。
function isListTurnSignal(ev: StreamEvent): boolean {
  return ev.type === StreamEventType.AgentMessage || isTurnFinishedNotice(ev)
}

// touchesCurrentSession 选出“本会话有轮次进展”的事件（ui 评审修复 5①，
// 票 09/决策 15 扩展）：本会话的 agent.message（终稿/续传消息落库）、
// 会话块指向本会话的 notice.created（一轮结束提醒，running→idle 时服务
// 端必发）、以及指向本会话的 request.created/request.updated（权限请求
// 的生灭——claude 等审批期间行状态就是 running，决策与超时拒绝都是状态
// 迁移点，快照必须随之刷新，否则“进行中/等待审批”不收敛）。其余事件与
// 本工作台无关。载荷按普通对象收，键缺/型不对返回 false（与对话面板同
// 一防御风格）。
function touchesCurrentSession(ev: StreamEvent): boolean {
  if (sessionID.value === '') return false
  if (ev.type === StreamEventType.AgentMessage) return ev.ref_id === sessionID.value
  if (ev.type === StreamEventType.NoticeCreated) {
    if (ev.payload === null || typeof ev.payload !== 'object') return false
    const payloadSession = (ev.payload as Record<string, unknown>).session
    return payloadSession !== null && typeof payloadSession === 'object' && (payloadSession as Record<string, unknown>).id === sessionID.value
  }
  if (ev.type === StreamEventType.RequestCreated || ev.type === StreamEventType.RequestUpdated) {
    const parsed = requestSummarySchema.safeParse(ev.payload)
    return parsed.success && parsed.data.session.id === sessionID.value
  }
  // 票 27：建会话/续开被远程助手拒绝——会话行已被服务端收敛 ended，
  // 这里重拉详情让状态徽标落到“已结束”。
  if (ev.type === StreamEventType.AgentSessionRejected) {
    return rejectionOf(ev.payload)?.sessionID === sessionID.value
  }
  // 票 35：服务端主动结束（代理断线，行已被标 ended）——离线结束后不
  // 再有任何轮次信号，这条事件是打开中页面收敛“已结束”的唯一途径。与
  // session_rejected 同形：ref_id=行 ID，载荷 {claude_session_id}=行 ID，
  // 两处任一命中当前行即算；不是拒绝语义：命中走既有静默重拉，不 toast
  // （上面的 toast 循环只认 AgentSessionRejected，本分支天然不进）。
  if (ev.type === StreamEventType.AgentSessionEnded) {
    return ev.ref_id === sessionID.value || endedRowIDOf(ev.payload) === sessionID.value
  }
  return false
}

// endedRowIDOf 宽松解析一条 agent.session_ended 载荷里的会话行 ID（票 35）：
// 键缺/型不对返回空串（载荷按普通对象收，防御风格与上方一致）。
function endedRowIDOf(payload: unknown): string {
  if (payload === null || typeof payload !== 'object') return ''
  const v = (payload as Record<string, unknown>).claude_session_id
  return typeof v === 'string' ? v : ''
}

// refreshSessionQuiet 静默重拉选中会话的详情：不清空旧快照（面板不闪
// loading/错误态），新详情原地替换；还停在本会话才套用（切会话竞态防御，
// 与 loadSession 的“先回未加载态”不同路）。失败保留旧快照、不进错误态，
// 但不吞掉——轻提示一次，下一条轮次信号会再试。
async function refreshSessionQuiet(): Promise<void> {
  const id = sessionID.value
  if (id === '') return
  try {
    const detail = await getClaudeSession(id)
    if (sessionID.value === id) session.value = detail
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}


// goList 窄屏对话态的返回键：回列表页 /chat（票 45 语义；票 53 起它旁边
// 另有“列表”抽屉按钮，二者分工：返回离开对话，列表就地切换）。
function goList(): void {
  void router.push('/chat')
}

// seenEventSeq 记挂载时刻的事件水位：轮次信号只对挂载之后新到的事件反
// 应（与对话面板同一初始化次序，历史事件由挂载时的详情/列表拉平，不需要
// 再反应一次）。
let seenEventSeq = 0

// proxyPoll 是代理面板的轻量轮询（票 27）：急停状态切换没有用户事件
// （announce 只是连接帧），轮询 GET /agent/proxies 让“已暂停”提示条在
// 恢复后自动解除，不依赖用户手动刷新。
let proxyPoll: ReturnType<typeof setInterval> | null = null

onMounted(() => {
  watchMedia()
  seenEventSeq = realtime.lastSeq
  void loadSession()
  window.addEventListener('popstate', onPopState)
  proxyPoll = setInterval(() => {
    if (sessionID.value !== '') void loadProxies().then(refreshSigningState)
  }, 15000)
})

onBeforeUnmount(() => {
  unwatchMedia()
  window.removeEventListener('popstate', onPopState)
  if (proxyPoll !== null) clearInterval(proxyPoll)
  proxyPoll = null
})

// 宽度跨过断点时收起抽屉：宽屏侧栏常驻，抽屉不该留着。
watch(isWide, (wide) => {
  if (wide) {
    sidebarOpen.value = false
    drawerPushed = false
  }
})

// 路由参数变化（点行切换/返回列表）：重拉选中会话的详情；列表不重拉，
// 高亮由 currentID 派生。
watch(sessionID, () => {
  void loadSession()
})

// 轮次信号（ui 评审修复 5①）：本会话的 agent.message / turn_finished
// 提醒到达时重拉详情与列表——steering 提示、头部与行内徽标因此随真实
// 状态收敛（服务端不发 session.updated，这是 web 侧唯一的状态通道）。
watch(
  () => realtime.lastSeq,
  () => {
    const fresh = realtime.events.filter((ev) => typeof ev.seq === 'number' && ev.seq > seenEventSeq)
    seenEventSeq = realtime.lastSeq
    if (fresh.some(touchesCurrentSession)) {
      void refreshSessionQuiet()
      // 列表徽标同拍保真：侧栏按这个计数静默重拉第一页（票 45）。
      listVersion.value += 1
    } else if (sessionID.value === '' && fresh.some(isListTurnSignal)) {
      // 评审：列表态（/chat）没有“本会话”，只看得到全局轮次信号——任何
      // agent.message 或一轮结束提醒都该让侧栏徽标收敛。
      listVersion.value += 1
    }
    // 票 27：建会话/续开被拒的 toast（事务性提示；状态徽标由上面的
    // 详情重拉收敛到“已结束”）。
    for (const ev of fresh) {
      if (ev.type !== StreamEventType.AgentSessionRejected) continue
      const rejection = rejectionOf(ev.payload)
      if (rejection === null || rejection.sessionID !== sessionID.value) continue
      showToast(t('sessions.chatSessionRejected', { reason: t(rejectionReasonKey(rejection.code)) }))
    }
  },
)
</script>

<template>
  <div
    class="chat-workspace"
    :class="{ 'chat-workspace--list': !isWide && sessionID === '' }"
    data-testid="chat-workspace"
  >
    <!-- 左栏：聊天侧栏（票 45）。桌面常驻；窄屏只在未选中会话（列表态，
         即 /chat）时显示。侧栏自己管数据与懒加载，工作台只把当前行与刷新
         计数传进去、接收“打开某条对话”。 -->
    <ChatSidebar
      v-if="showSide"
      :current-id="sessionID"
      :refresh-token="listVersion"
      :agentID="agentID"
      @open="openConversation"
      @select-agent="openAgent"
      @back-agents="backAgents"
    />

    <!-- 主区：对话。桌面常驻（未选会话给选择提示）；窄屏只在选中（对话
         态）时显示，头部带返回按钮回列表。头部只留展示名，短编号降级成
         meta 小字（票 34），状态词随状态着色（ui 评审修复 4）。 -->
    <section v-if="showMain" class="chat-workspace__main" data-testid="chat-main">
      <AppHeader v-if="sessionID !== ''" :title="mainTitle" :back="!isWide" @back="goList">
        <!-- 票 53：窄屏对话页左侧的“列表”按钮——把同一个侧栏作为抽屉
             拉出来；宽屏侧栏常驻，不渲染按钮。返回键保留（回 /chat）。 -->
        <template #leading>
          <button
            v-if="!isWide"
            type="button"
            class="chat-workspace__list-button"
            :aria-label="t('chatSidebar.openList')"
            :title="t('chatSidebar.openList')"
            data-testid="chat-open-sidebar"
            @click="toggleDrawer"
          ><van-icon name="bars" /></button>
        </template>
        <template #actions>
          <!-- 短编号 meta 小字（票 34）：次要标识不与标题同级，安静等宽
               小字收在动作区左侧；缺省（旧服务端）不渲染。 -->
          <span v-if="mainShortKey !== ''" class="chat-workspace__key tabular" data-testid="chat-main-key">{{ mainShortKey }}</span>
          <span
            v-if="mainStateKey !== null"
            class="chat-workspace__state"
            :class="`chat-workspace__state--${mainStateClass}`"
            data-testid="chat-main-state"
          >{{ t(mainStateKey) }}</span>
        </template>
      </AppHeader>
      <div class="chat-workspace__body">
        <van-empty v-if="sessionID === ''" :description="t('chatWorkspace.pickHint')" data-testid="chat-pick-empty" />
        <van-empty v-else-if="sessionMissing" :description="t('sessions.sessionMissing')" data-testid="chat-session-missing" />
        <EmptyState
          v-else-if="sessionLoadFailed && session === null"
          compact
          :text="t('common.loadFailed')"
          data-testid="chat-session-error"
        >
          <van-button size="small" round plain type="primary" data-testid="chat-session-retry" @click="loadSession">
            {{ t('common.retry') }}
          </van-button>
        </EmptyState>
        <van-loading v-else-if="session === null" class="chat-workspace__loading" vertical />
        <template v-else-if="chatReady">
          <!-- 注意：prop 名带大写 I，绑定必须写 :sessionID（与详情页同一约定）。
               票 48 A：hook 来源的对话只读——面板只渲染历史（消息、工具步骤
               行、轮次结束行），composer 换成一句说明 + “在电脑上继续”
               （接管）；没有输入、发送、停止与审批动作。代理会话照旧（票 32：
               remote/agentOffline 让“已结束”不再焊死输入，服务端自动续开）。 -->
          <SessionChatPanel
            :key="sessionID"
            class="chat-workspace__chat"
            full-height
            :sessionID="sessionID"
            :running="session?.state === 'running'"
            :ended="session?.state === 'ended'"
            :remote="isAgentSession"
            :read-only="!isAgentSession"
            :agent-offline="agentOffline"
            :paused="sessionPaused"
            :signing="signingState"
            :cwd="session?.cwd ?? ''"
            @pending-change="onPendingChange"
          >
            <template v-if="!isAgentSession" #composer>
              <div class="chat-workspace__readonly" data-testid="hook-readonly">
                <p class="chat-workspace__readonly-note">{{ t('sessions.hookReadOnlyNote') }}</p>
                <!-- 票 51：审批在只读模式里保留——告诉用户这里能同意/拒绝。 -->
                <p class="chat-workspace__readonly-note">{{ t('sessions.hookApprovalNote') }}</p>
                <van-button
                  size="small"
                  type="primary"
                  :loading="takingOver"
                  :disabled="takingOver || forkTarget.state !== 'ready'"
                  data-testid="hook-continue"
                  @click="continueOnComputer"
                >{{ t('sessions.hookContinueOnComputer') }}</van-button>
                <p
                  v-if="forkTarget.state === 'offline'"
                  class="chat-workspace__readonly-hint"
                  data-testid="hook-continue-hint"
                >{{ t('chatFork.offline') }}</p>
                <p
                  v-else-if="forkTarget.state === 'ambiguous'"
                  class="chat-workspace__readonly-hint"
                  data-testid="hook-continue-hint"
                >{{ t('chatFork.ambiguous') }}</p>
                <!-- 票 50：唯一在线助手但目录不在它的允许文件夹里——点击前
                     就说清楚，不等 409。 -->
                <p
                  v-else-if="forkTarget.state === 'notAllowed'"
                  class="chat-workspace__readonly-hint"
                  data-testid="hook-continue-hint"
                >{{ t('chatFork.notAllowed') }}</p>
              </div>
            </template>
          </SessionChatPanel>
        </template>
      </div>
    </section>

    <!-- 窄屏对话页的侧栏抽屉（票 53）：同一个 ChatSidebar，首次打开才挂载，
         关闭只隐藏（状态与缓存复用，不重复请求）。遮罩或列表按钮关闭，
         留在当前对话；系统返回键由 popstate 先关抽屉。 -->
    <div
      v-if="!isWide && sessionID !== '' && sidebarMounted"
      v-show="sidebarOpen"
      class="chat-workspace__drawer"
      data-testid="chat-drawer"
    >
      <div class="chat-workspace__drawer-overlay" data-testid="chat-drawer-overlay" @click="closeDrawer()"></div>
      <div class="chat-workspace__drawer-body">
        <ChatSidebar
          :current-id="sessionID"
          :refresh-token="listVersion"
          :agentID="agentID"
          @open="onDrawerOpen"
          @select-agent="openAgent"
          @back-agents="backAgents"
        />
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.chat-workspace {
  display: flex;
  height: 100vh;
  height: 100dvh;
  min-height: 0;
  background: var(--bg);

  // 主区：全高 flex 列——消息区吃掉剩余高度内部滚动（在 SessionChatPanel
  // 的 full 形态里），输入区贴底。
  &__main {
    flex: 1;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  &__body {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    padding: var(--sp-3) var(--sp-4) 0;
  }

  &__loading {
    flex: 1;
    padding: var(--sp-6);
  }

  // 窄屏对话页的“列表”按钮（票 53）：与 AppHeader 返回键同款圆形图标。
  &__list-button {
    display: flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: 34px;
    height: 34px;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-2);
    font-size: 18px;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover {
      background: var(--surface-2);
      color: var(--ink-1);
    }
  }

  // 侧栏抽屉（票 53）：左侧滑出，宽度小于整幅（露出遮罩可点）。
  &__drawer {
    position: fixed;
    inset: 0;
    z-index: 80;
  }

  &__drawer-overlay {
    position: absolute;
    inset: 0;
    background: rgba(0, 0, 0, 0.4);
  }

  &__drawer-body {
    position: relative;
    display: flex;
    width: 86%;
    max-width: 360px;
    height: 100%;
    background: var(--surface);
    box-shadow: var(--shadow-md);
    animation: chat-drawer-in 160ms var(--ease);
  }

  // 只读说明与接管入口（票 48 A）：一行淡字 + 一个动作，居中收拢，
  // 不与消息流抢空间（面板仍是 flex:1 的主体）。
  &__readonly {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: var(--sp-2);
    padding: var(--sp-2);
  }

  &__readonly-note {
    margin: 0;
    font-size: var(--fs-12);
    color: var(--ink-3);
    text-align: center;
  }

  &__readonly-hint {
    margin: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    text-align: center;
  }

  &__chat {
    flex: 1;
    min-height: 0;
  }

  // 主区头部短编号 meta 小字（票 34）：安静等宽小字，与状态词同档灰度，
  // 不与标题抢视觉。
  &__key {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-family: var(--font-mono);
  }

  // 主区头部状态词（ui 评审修复 4）：随状态着色，安静小字档（票 34 与
  // 列表行状态词同一语言：running 强调色 / waiting 警示色 / 其余灰）。
  &__state {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 500;
    color: var(--ink-3);
    white-space: nowrap;

    &--running {
      color: var(--accent-strong);
    }

    &--waiting {
      color: var(--warning);
    }

    &--ended {
      color: var(--ink-4);
    }
  }

  // 窄屏单栏两态：侧栏与对话各占满整幅（侧栏宽度由 ChatSidebar 自己按
  // 断点收——桌面 300px 固定列、窄屏占满）。
  @media (max-width: 899.98px) {
    &__body {
      padding: var(--sp-2) var(--sp-3) 0;
    }

    // 列表态（/chat）底部有全局标签栏（App 只在 /chat 精确路径显示）：
    // 让出它的高度，100dvh 才不会把页面撑出一截可滚动的空白。
    &--list {
      height: calc(100dvh - 50px);
    }
  }
}

// 抽屉滑入（票 53）：只做一次短位移，减弱动效偏好下由全局规则退化。
@keyframes chat-drawer-in {
  from {
    transform: translateX(-100%);
  }
  to {
    transform: none;
  }
}
</style>
