<script setup lang="ts">
// 对话工作台（remote-agent 票 08 + 票 15，spec 3.5/4.4/决策 21）：点开一
// 个会话进入独立对话视图——桌面（≥900px）双栏，左栏会话列表随点随切（路
// 由参数 /chat/:id 驱动，不整页刷新），右侧全高聊天主区（messenger 气泡
// + 贴底跟随 + 流式气泡，见 SessionChatPanel）；窄屏单栏两态（列表 ↔ 对
// 话，返回按钮回列表）。
//
// 数据复用：列表走 listClaudeSessions（与 /sessions 同一来源），行要素
// 复用 chatWorkspaceModel/formatRelative；会话详情只在选中时拉一次
// getClaudeSession——面板需要 running/ended。会话界面统一（票 15）：不再
// 按 source gate——所有会话渲染同一面板；hook 会话的消息流呈现过程痕迹
// （面板的权限痕迹拉取按会话行 ID 工作，天然可用），composer 区域经插槽
// 换成 ChatForkCard（分叉续开卡，ADR-0014）。目标代理从代理面板的在线代
// 理里选（pickForkAgent）；分叉成功 replace 到分叉出的新会话行——新行即
// 代理托管会话，对话立即可用。“新建远程会话”入口跳回 /sessions：完整的
// 代理面板（在线状态、白名单、可续开列表）在那里，这里只保留轻量入口。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showConfirmDialog, showToast } from 'vant'
import { ApiError } from '@/api/client'
import { getClaudeSession, listAgentProxies, listClaudeSessions, resumeAgentSession } from '@/api/endpoints'
import { requestSummarySchema } from '@/api/schema'
import type { AgentProxy, SessionDetail, SessionSummary, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import AppHeader from '@/components/AppHeader.vue'
import ChatForkCard from '@/components/ChatForkCard.vue'
import ChatSessionList from '@/components/ChatSessionList.vue'
import EmptyState from '@/components/EmptyState.vue'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { pickForkAgent, sessionDisplayName, stateLabelKey } from '@/components/chatWorkspaceModel'
import { rejectionOf, rejectionReasonKey } from '@/components/agentRejections'
import { resumeTargetId } from '@/components/agentPanelModel'
import { findProxyByTokenName, proxySigningStateOf, UNSIGNED_STATE } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { useRealtimeStore } from '@/stores/realtime'

// WIDE_QUERY 桌面双栏断点：≥900px 双栏，窄屏单栏两态。CHROME_QUERY 是
// 全局导航断点（≥1024px 出侧栏）：/chat 不在底部标签栏的页面清单里，
// 断点之下的列表态需要一个返回箭头，不然进得来出不去。
const WIDE_QUERY = '(min-width: 900px)'
const CHROME_QUERY = '(min-width: 1024px)'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
// 实时事件是工作台状态保真的唯一通道（ui 评审修复 5①）：服务端不发
// session.updated，会话状态的 running→idle 迁移只能靠轮次信号重拉详情。
const realtime = useRealtimeStore()

const sessionID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))

type ListState = 'loading' | 'ready' | 'error'

const listState = ref<ListState>('loading')
const sessions = ref<SessionSummary[]>([])
// session 选中会话的详情：对话面板按它取 running/ended 与来源；404 表示
// 未知或不属于当前用户（api.md 第 2 节），普通失败给可重试错误态。
const session = ref<SessionDetail | null>(null)
const sessionMissing = ref(false)
const sessionLoadFailed = ref(false)

// isWide/hasChrome 由 matchMedia 驱动；matchMedia 不可用的环境（旧内核/
// 测试桩缺失）按窄屏收——单栏有返回按钮兜底，布局不塌。
const isWide = ref(false)
const hasChrome = ref(false)
let wideList: MediaQueryList | null = null
let chromeList: MediaQueryList | null = null

function onMediaChange(): void {
  if (wideList !== null) isWide.value = wideList.matches
  if (chromeList !== null) hasChrome.value = chromeList.matches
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
  chromeList = window.matchMedia(CHROME_QUERY)
  onMediaChange()
  onList(wideList)
  onList(chromeList)
}

function unwatchMedia(): void {
  if (wideList !== null) offList(wideList)
  if (chromeList !== null) offList(chromeList)
  wideList = null
  chromeList = null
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

// forking 分叉请求在途：分叉卡转加载态并禁用，防重复提交（与发送的
// sending 门同一风格）。
const forking = ref(false)

// forkSession 执行分叉续开：成功后 replace 到分叉出的新会话行（不留在返
// 回链里——旧会话没有“返回”价值，新行即代理托管会话）；失败 toast 服务
// 端消息（离线/白名单外都是它的权威语义），停在原会话可重试。hook 会话有
// 行，服务端从行上取 cwd，无需 folder。
async function forkSession(): Promise<void> {
  const target = forkTarget.value
  const detail = session.value
  if (target.state !== 'ready' || target.agentId === '' || detail === null || forking.value) return
  forking.value = true
  try {
    const created = await resumeAgentSession({ agent_id: target.agentId, session_id: detail.session_key ?? '', fork: true })
    await router.replace(`/chat/${resumeTargetId(created.claude_session_id, sessionID.value)}`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.resumeFailed'))
  } finally {
    forking.value = false
  }
}

// takeoverSession 接管原会话（票 19 方案 C，spec 决策 31）：分叉卡的次级
// 动作——确认弹窗醒目写明并发写风险，确认后才以 mode=takeover 调用（原地
// --resume，单线历史）；成功后 replace 到接管目标行（服务端建的新行，键
// =源会话键）。取消即返回，不发请求。
async function takeoverSession(): Promise<void> {
  const target = forkTarget.value
  const detail = session.value
  if (target.state !== 'ready' || target.agentId === '' || detail === null || forking.value) return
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
  forking.value = true
  try {
    const created = await resumeAgentSession({ agent_id: target.agentId, session_id: detail.session_key ?? '', mode: 'takeover' })
    await router.replace(`/chat/${resumeTargetId(created.claude_session_id, sessionID.value)}`)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.resumeFailed'))
  } finally {
    forking.value = false
  }
}

// 选中非代理会话时拉代理面板快照（分叉目标的数据源）；代理会话与未选中
// 时不拉。详情静默刷新（轮次信号）到达时同样重拉——在线状态跟着收敛。
watch(
  () => [sessionID.value, session.value?.source, session.value?.state] as const,
  () => {
    if (sessionID.value === '' || session.value === null) return
    // 分叉卡与签名判定都需要代理面板快照（票 15 / 票 24）。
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

// loadList 拉会话列表：失败给可重试错误态（列表是工作台的另一半，不能
// 静默空着）。
async function loadList(): Promise<void> {
  listState.value = 'loading'
  try {
    sessions.value = await listClaudeSessions()
    listState.value = 'ready'
  } catch (err) {
    listState.value = 'error'
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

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

// select 点行切换：同会话不重复导航；路由参数驱动，组件按 sessionID 响应。
function select(id: string): void {
  if (id === sessionID.value) return
  void router.push(`/chat/${id}`)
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

// refreshListQuiet 静默重拉列表：只换数据不动加载态（列表不闪 loading，
// 行徽标随轮次迁移保真）。失败保留旧行——列表是次级展示，旧行仍可读，
// 不弹提示抢主区的报错位；下一条轮次信号再试（best-effort，注释即契约）。
async function refreshListQuiet(): Promise<void> {
  try {
    sessions.value = await listClaudeSessions()
  } catch {
    // best-effort：静默失败可接受。
  }
}

// goList 窄屏对话态返回列表；goSessions 去会话页签（完整代理面板所在）。
function goList(): void {
  void router.push('/chat')
}

function goSessions(): void {
  void router.push('/sessions')
}

// seenEventSeq 记挂载时刻的事件水位：轮次信号只对挂载之后新到的事件反
// 应（与对话面板同一初始化次序，历史事件由挂载时的 loadSession/loadList
// 拉平，不需要再反应一次）。
let seenEventSeq = 0

// proxyPoll 是代理面板的轻量轮询（票 27）：急停状态切换没有用户事件
// （announce 只是连接帧），轮询 GET /agent/proxies 让“已暂停”提示条在
// 恢复后自动解除，不依赖用户手动刷新。
let proxyPoll: ReturnType<typeof setInterval> | null = null

onMounted(() => {
  watchMedia()
  seenEventSeq = realtime.lastSeq
  void loadList()
  void loadSession()
  proxyPoll = setInterval(() => {
    if (sessionID.value !== '') void loadProxies().then(refreshSigningState)
  }, 15000)
})

onBeforeUnmount(() => {
  unwatchMedia()
  if (proxyPoll !== null) clearInterval(proxyPoll)
  proxyPoll = null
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
      void refreshListQuiet()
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
  <div class="chat-workspace" data-testid="chat-workspace">
    <!-- 左栏：会话列表。桌面常驻；窄屏只在未选中会话（列表态）时显示。 -->
    <aside v-if="showSide" class="chat-workspace__side" data-testid="chat-side">
      <div class="chat-workspace__side-head">
        <!-- 全局导航不在场（<1024px）时给返回箭头：/chat 不在底部标签栏
             的页面清单里，列表态不能进得来出不去。 -->
        <button
          v-if="!hasChrome"
          type="button"
          class="chat-workspace__side-back"
          :aria-label="t('common.back')"
          data-testid="chat-side-back"
          @click="goSessions"
        >
          <van-icon name="arrow-left" />
        </button>
        <h1 class="chat-workspace__side-title">{{ t('sessions.title') }}</h1>
        <van-button size="small" plain round type="primary" data-testid="chat-new-session" @click="goSessions">
          {{ t('agentPanel.newSession') }}
        </van-button>
      </div>
      <van-loading v-if="listState === 'loading'" class="chat-workspace__list-loading" />
      <EmptyState v-else-if="listState === 'error'" compact :text="t('common.loadFailed')" data-testid="chat-list-error">
        <van-button size="small" round plain type="primary" data-testid="chat-list-retry" @click="loadList">
          {{ t('common.retry') }}
        </van-button>
      </EmptyState>
      <van-empty v-else-if="sessions.length === 0" :description="t('sessions.empty')" data-testid="chat-list-empty" />
      <div v-else class="chat-workspace__list-body">
        <ChatSessionList :sessions="sessions" :currentID="sessionID" @select="select" />
      </div>
    </aside>

    <!-- 主区：对话。桌面常驻（未选会话给选择提示）；窄屏只在选中（对话
         态）时显示，头部带返回按钮回列表。头部只留展示名，短编号降级成
         meta 小字（票 34），状态词随状态着色（ui 评审修复 4）。 -->
    <section v-if="showMain" class="chat-workspace__main" data-testid="chat-main">
      <AppHeader v-if="sessionID !== ''" :title="mainTitle" :back="!isWide" @back="goList">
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
          <!-- 顶部说明行（票 15）：hook 会话给一行来源说明，代理会话不给
               （说明行只服务“这个会话为什么不能直接输入”的疑问）。 -->
          <p v-if="!isAgentSession" class="chat-workspace__local-note" data-testid="chat-local-note">
            {{ t('chatWorkspace.localNote') }}
          </p>
          <!-- 注意：prop 名带大写 I，绑定必须写 :sessionID（与详情页同一约定）。
               hook 会话把 composer 换成分叉续开卡（票 15）：布局与消息流同一
               面板，只有输入端形态不同。票 32：remote/agentOffline 让远程会
               话的“已结束”不再焊死输入——服务端经 message.send 自动续开。 -->
          <SessionChatPanel
            :key="sessionID"
            class="chat-workspace__chat"
            full-height
            :sessionID="sessionID"
            :running="session?.state === 'running'"
            :ended="session?.state === 'ended'"
            :remote="isAgentSession"
            :agent-offline="agentOffline"
            :paused="sessionPaused"
            :signing="signingState"
            :cwd="session?.cwd ?? ''"
            @pending-change="onPendingChange"
          >
            <template v-if="!isAgentSession" #composer>
              <ChatForkCard :state="forkTarget.state" :busy="forking" @fork="forkSession" @takeover="takeoverSession" />
            </template>
          </SessionChatPanel>
        </template>
      </div>
    </section>
  </div>
</template>

<style lang="scss" scoped>
.chat-workspace {
  display: flex;
  height: 100vh;
  height: 100dvh;
  min-height: 0;
  background: var(--bg);

  // 左栏（约 280px）：列表列，桌面常驻、窄屏占满。
  &__side {
    flex: 0 0 280px;
    width: 280px;
    min-width: 0;
    min-height: 0;
    display: flex;
    flex-direction: column;
    border-right: 1px solid var(--border);
    background: var(--surface);
  }

  &__side-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2);
    padding: var(--sp-3) var(--sp-3);
    border-bottom: 1px solid var(--border);
  }

  // 返回箭头（AppHeader 同款圆形按钮）：窄屏/无侧栏断点下的列表态出口。
  &__side-back {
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

    &:active {
      background: var(--accent-tint);
      color: var(--accent);
    }
  }

  &__side-title {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-15);
    font-weight: 600;
    color: var(--ink-1);
    margin: 0;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__list-loading {
    padding: var(--sp-6);
    text-align: center;
  }

  &__list-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: var(--sp-3);
  }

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

  // 顶部说明行（票 15）：hook 会话的来源说明——一行淡字，不与消息流抢
  // 空间（面板仍是 flex:1 的主体）。
  &__local-note {
    flex-shrink: 0;
    margin: 0 0 var(--sp-2);
    padding: var(--sp-1) var(--sp-2);
    border-radius: var(--radius-md, 8px);
    background: var(--surface-2);
    font-size: var(--fs-12);
    color: var(--ink-3);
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

  // 窄屏单栏两态：列表与对话各占满整幅。
  @media (max-width: 899.98px) {
    &__side {
      flex: 1;
      width: 100%;
      border-right: none;
    }

    &__body {
      padding: var(--sp-2) var(--sp-3) 0;
    }
  }
}
</style>
