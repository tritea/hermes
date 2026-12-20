<script setup lang="ts">
// 对话工作台（remote-agent 票 08 + 票 15；票 45 起侧栏即聊天工具的唯一
// 列表）。桌面（≥900px）双栏——左栏是聊天侧栏（ChatSidebar：页签、助手
// 列表、文件夹树、懒加载、动作面板），右栏是全高聊天主区
// （SessionChatPanel）。票 55 修订：桌面不再有“助手列 | 树列”三栏，侧栏
// 内部与手机完全同构的两层钻取（助手列表 → 该助手的树，返回键回列表）；
// 窄屏单栏两态（/chat 是侧栏占满，/chat/:id 只显示对话，返回键回 /chat；
// 对话页可拉出抽屉，票 53 的编排拆在 useChatDrawer）。
//
// 页内没有任何层级状态：列表与对话只由路由决定（agent 查询参数 + 会话
// ID）。会话详情只在选中时拉一次 getClaudeSession——面板需要 running/
// ended。票 48 A 起 hook 来源的对话只读：composer 换成说明 +
// “在电脑上继续”（接管，渲染块拆在 ChatHookContinue）。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showConfirmDialog, showToast } from 'vant'
import { ApiError } from '@/api/client'
import { getClaudeSession, listAgentProxies, resumeAgentSession } from '@/api/endpoints'
import type { AgentProxy, SessionDetail, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import AppHeader from '@/components/AppHeader.vue'
import ChatEmptyHint from '@/components/ChatEmptyHint.vue'
import ChatHookContinue from '@/components/ChatHookContinue.vue'
import ChatInterjectComposer from '@/components/ChatInterjectComposer.vue'
import ChatStopHoldBanner from '@/components/ChatStopHoldBanner.vue'
import ChatModelSwitch from '@/components/ChatModelSwitch.vue'
import ChatSidebar from '@/components/ChatSidebar.vue'
import { offersModels } from '@/components/chatModelModel'
import EmptyState from '@/components/EmptyState.vue'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { pickForkAgent, sessionDisplayName, stateLabelKey } from '@/components/chatWorkspaceModel'
import { rejectionOf, rejectionReasonKey } from '@/components/agentRejections'
import { resumeTargetId } from '@/components/agentPanelModel'
import { modelForWire, resumePayload } from '@/security/commandPayload'
import { commandAuth, findProxyByTokenName, proxySigningStateOf, UNSIGNED_STATE } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_RESUME } from '@/security/signing'
import { useChatDrawer } from '@/views/useChatDrawer'
import { isListTurnSignal, touchesCurrentSession } from '@/views/chatTurnSignals'
import { useChatInterject } from '@/views/useChatInterject'
import { useChatViewFollow, waitForWritableDetail } from '@/views/useChatViewFollow'
import { useRealtimeStore } from '@/stores/realtime'

// WIDE_QUERY 桌面双栏断点：≥900px 双栏，窄屏单栏两态（票 45）。
const WIDE_QUERY = '(min-width: 900px)'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
// 实时事件是工作台状态保真的唯一通道（ui 评审修复 5①）：轮次信号重拉
// 详情与侧栏列表（refreshToken 计数）。
const realtime = useRealtimeStore()

const sessionID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))

// agentID 侧栏选中的助手（票 52 修订）：层级放在路由的 agent 查询参数里
// ——刷新、深链、系统返回键都对得上。
const agentID = computed(() => (typeof route.query.agent === 'string' ? route.query.agent : ''))

// openAgent 进入某助手的会话树（第二层）：在当前位置加 agent 参数（push，
// 系统返回键因此回到第一层）。
function openAgent(id: string): void {
  if (id === '') return
  void router.push({ query: { ...route.query, agent: id } })
}

// backAgents 回到助手列表：去掉 agent 参数（replace——应用内返回不与
// 浏览器历史叠加）。
function backAgents(): void {
  const rest = { ...route.query }
  delete rest.agent
  void router.replace({ query: rest })
}

// —— 窄屏抽屉（票 53，编排拆在 useChatDrawer）——
const drawer = useChatDrawer()

// listVersion 侧栏列表的刷新计数：本会话的轮次信号到达时 +1，侧栏据此
// 静默重拉第一页（票 45；面板详情走 refreshSessionQuiet）。
const listVersion = ref(0)

// session 选中会话的详情：对话面板按它取 running/ended 与来源；404 表示
// 未知或不属于当前用户（api.md 第 2 节）。
const session = ref<SessionDetail | null>(null)
const sessionMissing = ref(false)
const sessionLoadFailed = ref(false)

// —— 宽窄断点（一个 matchMedia：≥900 双栏，窄屏单栏两态）——
const isWide = ref(false)
let wideList: MediaQueryList | null = null

function bindList(query: string, set: (v: boolean) => void): MediaQueryList | null {
  if (typeof window.matchMedia !== 'function') return null
  const list = window.matchMedia(query)
  const apply = (): void => set(list.matches)
  apply()
  if (typeof list.addEventListener === 'function') list.addEventListener('change', apply)
  else if (typeof list.addListener === 'function') list.addListener(apply)
  return list
}

function unbindList(list: MediaQueryList | null, apply: () => void): void {
  if (list === null) return
  if (typeof list.removeEventListener === 'function') list.removeEventListener('change', apply)
  else if (typeof list.removeListener === 'function') list.removeListener(apply)
}

const applyWide = (): void => {
  isWide.value = wideList?.matches === true
}

function watchMedia(): void {
  wideList = bindList(WIDE_QUERY, (v) => {
    isWide.value = v
  })
  applyWide()
}

function unwatchMedia(): void {
  unbindList(wideList, applyWide)
  wideList = null
}

// 双栏/两态的显示条件：桌面两栏都在；窄屏按是否选中会话二选一。
const showSide = computed(() => isWide.value || sessionID.value === '')
const showMain = computed(() => isWide.value || sessionID.value !== '')

// chatReady 不按来源 gate（票 15，spec 决策 21）：所有会话渲染同一面板。
const chatReady = computed(() => session.value !== null && !sessionMissing.value)

// isAgentSession 代理托管会话判定：composer 形态与顶部说明行的开关。
const isAgentSession = computed(() => session.value?.source === 'agent')
const viewOnly = computed(() => session.value?.view_only === true) // 票 65 只读跟随行
const chatReadOnly = computed(() => !isAgentSession.value || viewOnly.value)

// —— 分叉续开（票 15 / ADR-0014；票 48 A 起只读详情的接管目标）——
const proxies = ref<AgentProxy[] | null>(null)

async function loadProxies(): Promise<void> {
  try {
    proxies.value = await listAgentProxies()
  } catch {
    proxies.value = null
  }
}

const { followSessionID, following, followTarget, view: viewProgress } = useChatViewFollow({
  detail: () => session.value, proxies: () => proxies.value ?? [], t, toast: showToast, // 票 65 看进展
})

// —— 插话（票 67）：只读形态且详情 interject.enabled 是唯一判据；出现与
// 禁用判定、气泡、留话、撤销、结束等待与事件收敛都在 useChatInterject。 ——
const {
  items: interjections, sending: interjectSending, ending: holdEnding, noteKey: interjectNoteKey,
  disabled: interjectDisabled, interjectable, interjectReason, sentSeq: interjectSentSeq,
  send: sendInterjection, revoke: revokeInterjection,
  endHold: endInterjectHold, onStreamEvent: onInterjectEvent, touchesNotice: interjectTouchesNotice,
} = useChatInterject({
  detail: () => session.value, followTarget: () => followTarget.value, proxies: () => proxies.value ?? [],
  chatReadOnly: () => chatReadOnly.value, t, toast: showToast, refreshDetail: refreshSessionQuiet,
})

// forkTarget 分叉目标的纯判定：会话键缺与目录无法唯一命中一样按目标不明
// 收——不出猜测性请求。
const forkTarget = computed(() => {
  const detail = session.value
  if (detail === null || (isAgentSession.value && !viewOnly.value)) return { state: 'offline' as const, agentId: '' }
  if (detail.session_key === undefined || detail.session_key === '') return { state: 'ambiguous' as const, agentId: '' }
  return pickForkAgent(proxies.value ?? [], detail.cwd ?? '')
})

// signingState 是当前会话所在助手的签名要求（票 24）。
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

// sessionPaused 当前会话所在远程助手是否在本机暂停（票 27）。
const sessionPaused = computed(() => {
  const detail = session.value
  if (detail === null) return false
  const proxy = findProxyByTokenName(proxies.value ?? [], detail.token_name ?? '')
  return proxy?.paused === true
})

// agentOffline 当前会话所在远程助手是否离线（票 32 追加）：ended 的远程
// 会话不再禁输入——离线时面板给“上线后自动继续”的提示。
const agentOffline = computed(() => {
  const detail = session.value
  if (detail === null) return false
  const proxy = findProxyByTokenName(proxies.value ?? [], detail.token_name ?? '')
  return proxy?.online !== true
})

// takingOver 接管请求在途：按钮转加载态并禁用，防重复提交。
const takingOver = ref(false)

// continueOnComputer 在电脑上继续（票 48 A）：只读详情唯一的动作，走既有
// 接管流程——确认弹窗 → 签名/配对检查 → mode=takeover 原地续开 →
// replace 到接管目标行。失败 toast 服务端消息，停在原会话可重试。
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
    // 票 58：既有行带 model/effort 时，续开请求体与签名载荷都要带上——
    // 服务端按请求原样下发，不替客户端补值；空/“默认”不带键。
    const model = modelForWire(detail.model ?? '')
    const effort = detail.effort ?? ''
    const auth = await commandAuth(
      signing,
      SIGN_ACTION_RESUME,
      resumePayload({ cwd: folder, fork: false, session_id: sessionKey, model, effort }),
    )
    const created = await resumeAgentSession({
      agent_id: target.agentId,
      session_id: sessionKey,
      folder,
      mode: 'takeover',
      ...(model !== '' ? { model } : {}),
      ...(effort !== '' ? { effort } : {}),
      auth,
    })
    const targetID = resumeTargetId(created.claude_session_id, sessionID.value)
    await router.replace(`/chat/${targetID}`)
    if (chatReadOnly.value || targetID === sessionID.value) {
      await waitForWritableDetail(targetID, () => sessionID.value === targetID, (detail) => { session.value = detail })
    }
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('agentPanel.resumeFailed'))
  } finally {
    takingOver.value = false
  }
}

// 选中会话时拉代理面板快照；详情静默刷新（轮次信号）到达时同样重拉。
watch(
  () => [sessionID.value, session.value?.source, session.value?.state] as const,
  () => {
    if (sessionID.value === '' || session.value === null) return
    void loadProxies().then(refreshSigningState)
  },
)

// pendingPerms 是对话面板上报的本会话 pending 权限数（票 09/决策 13）。
const pendingPerms = ref(0)

function onPendingChange(count: number): void {
  pendingPerms.value = count
}

// mainStateKey 主区头部徽标的文案键：pending 权限优先于会话状态；封闭
// 词汇内才给，未知或未选会话不给徽标。
const mainStateKey = computed(() => {
  if (session.value === null || viewOnly.value) return null
  if (pendingPerms.value > 0) return 'sessions.chatAwaitingApproval'
  return stateLabelKey(session.value.state)
})

// mainStateClass 徽标着色键：等待审批走 warning 色，其余跟会话状态。
const mainStateClass = computed(() => {
  if (session.value === null) return ''
  if (pendingPerms.value > 0) return 'waiting'
  return session.value.state
})

// mainTitle 主区标题（票 34 降级）：只留展示名；未选会话时用列表页标题。
const mainTitle = computed(() => {
  const detail = session.value
  if (sessionID.value === '' || detail === null) return t('sessions.title')
  return sessionDisplayName(detail)
})

// mainShortKey 头部 meta 小字的短编号（票 34）：缺省不渲染。
const mainShortKey = computed(() => (sessionID.value === '' ? '' : (session.value?.short_key ?? '')))

// —— 票 58：对话头部的模型切换 ——
// sessionProxy 是当前会话所在远程助手（会话没有 agent_id，按 token 名对照）。
const sessionProxy = computed(() => findProxyByTokenName(proxies.value ?? [], session.value?.token_name ?? ''))
// showModelSwitch：远程会话且该助手有清单才出芯片；芯片出现时短编号让位
// （390px 下头部放得下：模型 + 状态 + 全屏）。
// 离线时若这段对话已有模型取值，保留芯片显示标签（组件置禁用并提示）；
// 从未上报过清单的助手仍不渲染（今天的头部）。
const hasSessionModelChoice = computed(
  () => (session.value?.model ?? '') !== '' || (session.value?.effort ?? '') !== '',
)
const showModelSwitch = computed(
  () =>
    isAgentSession.value &&
    !viewOnly.value &&
    offersModels(sessionProxy.value) &&
    (!agentOffline.value || hasSessionModelChoice.value),
)
// modelSwitching 是切换在途：芯片加载态 + 面板确定键禁用 + 发送键禁用
// （避免用旧取值签名的消息与已更新的行对不上）。
const modelSwitching = ref(false)

function onModelSwitching(value: boolean): void {
  modelSwitching.value = value
}

// onModelSwitched 用 200 回应（与详情同形）刷新会话：头部标签、下一轮
// 生效旁注与后续 message.send 的签名取值都随之更新。
function onModelSwitched(detail: SessionDetail): void {
  // 切换在途时用户可能已切到别的对话：迟到的回应不能覆盖当前快照。
  if (detail.id !== sessionID.value) return
  session.value = detail
  listVersion.value += 1
}

// loadSession 拉选中会话的详情：切会话先回未加载态。
async function loadSession(): Promise<void> {
  session.value = null
  sessionMissing.value = false
  sessionLoadFailed.value = false
  pendingPerms.value = 0
  // 换对话时放弃上一个会话的切换在途标记（迟到的回应由 onModelSwitched
  // 的 id 守卫丢弃）。
  modelSwitching.value = false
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

// openConversation 侧栏点开一条对话：同会话不重复导航。
function openConversation(id: string): void {
  if (id === '' || id === sessionID.value) return
  void router.push(`/chat/${id}`)
}

// refreshSessionQuiet 静默重拉选中会话的详情：不清空旧快照，失败保留旧
// 快照、不进错误态，但不吞掉——轻提示一次。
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

// goList 窄屏对话态的返回键：回列表页 /chat（票 53 起旁边另有“列表”抽屉
// 按钮：返回离开对话，列表就地切换）。
function goList(): void {
  void router.push('/chat')
}

// seenEventSeq 记挂载时刻的事件水位：轮次信号只对挂载之后新到的事件反应。
let seenEventSeq = 0

// proxyPoll 是代理面板的轻量轮询（票 27）：急停状态切换没有用户事件，
// 轮询让“已暂停”提示条在恢复后自动解除。
let proxyPoll: ReturnType<typeof setInterval> | null = null

onMounted(() => {
  watchMedia()
  seenEventSeq = realtime.lastSeq
  void loadSession()
  window.addEventListener('popstate', drawer.onPopState)
  proxyPoll = setInterval(() => {
    if (sessionID.value !== '') void loadProxies().then(refreshSigningState)
  }, 15000)
})

onBeforeUnmount(() => {
  unwatchMedia()
  window.removeEventListener('popstate', drawer.onPopState)
  if (proxyPoll !== null) clearInterval(proxyPoll)
  proxyPoll = null
})

// 宽度跨过断点时收起抽屉：宽屏侧栏常驻，抽屉不该留着。
watch(isWide, (wide) => {
  drawer.collapseOnWide(wide)
})

// 路由参数变化（点行切换/返回列表）：重拉选中会话的详情。
watch(sessionID, () => {
  void loadSession()
})

// 轮次信号（决策 15）：本会话的事件重拉详情与列表；列表态看全局轮次信号；
// 拒绝事件 toast（票 27）。匹配规则在 chatTurnSignals；插话的事件收敛
// （instruction.updated 原地替换、挂起提醒重拉详情）逐条交给组合式函数。
watch(
  () => realtime.lastSeq,
  () => {
    const fresh = realtime.events.filter((ev) => typeof ev.seq === 'number' && ev.seq > seenEventSeq)
    seenEventSeq = realtime.lastSeq
    const signalCtx = { sessionID: sessionID.value, interjectNotice: interjectTouchesNotice }
    if (fresh.some((ev) => touchesCurrentSession(ev, signalCtx))) {
      void refreshSessionQuiet()
      listVersion.value += 1
    } else if (sessionID.value === '' && fresh.some(isListTurnSignal)) {
      listVersion.value += 1
    }
    for (const ev of fresh) {
      onInterjectEvent(ev)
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
         即 /chat）时显示。侧栏内部是两层钻取（助手列表 → 树），工作台只把
         当前行、助手选择与刷新计数传进去、接收“打开某条对话”。 -->
    <ChatSidebar
      v-if="showSide"
      :current-id="sessionID"
      :refresh-token="listVersion"
      :agentID="agentID"
      @open="openConversation"
      @select-agent="openAgent"
      @back-agents="backAgents"
    />

    <!-- 主区：对话。桌面常驻（未选会话给轻提示）；窄屏只在选中（对话态）
         时显示，头部带返回按钮回列表与“列表”抽屉按钮（票 53）。 -->
    <section v-if="showMain" class="chat-workspace__main" data-testid="chat-main">
      <!-- 全屏按钮（票 61）：窄屏由页头自带（app-fullscreen）；桌面侧栏
           常驻、树层头部有一颗，页头关掉避免同屏两个。 -->
      <AppHeader v-if="sessionID !== ''" :title="mainTitle" :back="!isWide" :fullscreen="!isWide" @back="goList">
        <template #leading>
          <button
            v-if="!isWide"
            type="button"
            class="chat-workspace__list-button"
            :aria-label="t('chatSidebar.openList')"
            :title="t('chatSidebar.openList')"
            data-testid="chat-open-sidebar"
            @click="drawer.toggleDrawer()"
          ><van-icon name="bars" /></button>
        </template>
        <template #actions>
          <!-- 票 58：模型芯片（有清单的远程会话才出现）。点开切换，运行中
               切换成功后芯片旁注“下一轮生效”。 -->
          <ChatModelSwitch
            v-if="showModelSwitch"
            :key="sessionID"
            :session="session"
            :proxy="sessionProxy"
            :signing="signingState"
            :switching="modelSwitching"
            :running="session?.state === 'running'"
            @switching="onModelSwitching"
            @switched="onModelSwitched"
          />
          <!-- 短编号 meta 小字（票 34）：安静等宽小字；缺省不渲染。芯片
               出现时让位（票 58：390px 下模型 + 状态 + 全屏才放得下）。 -->
          <span v-if="mainShortKey !== '' && !showModelSwitch" class="chat-workspace__key tabular" data-testid="chat-main-key">{{ mainShortKey }}</span>
          <span
            v-if="mainStateKey !== null"
            class="chat-workspace__state"
            :class="`chat-workspace__state--${mainStateClass}`"
            data-testid="chat-main-state"
          >{{ t(mainStateKey) }}</span>
        </template>
      </AppHeader>
      <div class="chat-workspace__body">
        <!-- 桌面未选会话（票 55）：统一的“图标 + 一句话”轻提示。 -->
        <ChatEmptyHint
          v-if="sessionID === ''"
          :text="t('chatWorkspace.pickHint')"
          data-testid="chat-pick-empty"
        />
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
        <!-- 加载骨架（票 55）：不再转圈。 -->
        <div v-else-if="session === null" class="chat-workspace__skeleton" aria-hidden="true">
          <span v-for="i in 5" :key="i" class="chat-workspace__bone" :style="{ width: `${88 - (i % 3) * 12}%` }"></span>
        </div>
        <template v-else-if="chatReady">
          <!-- 注意：prop 名带大写 I，绑定必须写 :sessionID（与详情页同一
               约定）。票 48 A：hook 来源的对话只读——composer 换成说明 +
               “在电脑上继续”（ChatHookContinue）。 -->
          <SessionChatPanel
            :key="sessionID"
            class="chat-workspace__chat"
            full-height
            :sessionID="sessionID"
            :messagesSessionID="followSessionID || sessionID"
            :running="session?.state === 'running'"
            :ended="session?.state === 'ended'"
            :remote="isAgentSession"
            :read-only="chatReadOnly"
            :agent-offline="agentOffline"
            :paused="sessionPaused"
            :signing="signingState"
            :cwd="session?.cwd ?? ''"
            :switching="modelSwitching"
            :model="session?.model ?? ''"
            :effort="session?.effort ?? ''"
            :interjections="interjections"
            @pending-change="onPendingChange"
            @revoke-interject="revokeInterjection"
          >
            <!-- 挂起横幅（票 67）：值守挂起倒计时与“结束等待”，不受消息流空态分支影响。 -->
            <template #banner>
              <ChatStopHoldBanner v-if="session?.interject?.hold_until" :until="session.interject.hold_until"
                :ending="holdEnding" @end="endInterjectHold"
              />
            </template>
            <template v-if="chatReadOnly" #composer>
              <!-- 票 67：可插话 → 输入框 + 紧凑动作块（说明由输入框承担）；
                   内联“看进展”只在还没有跟随行的本机行页面显示。 -->
              <ChatInterjectComposer v-if="interjectable" :note-key="interjectNoteKey" :disabled="interjectDisabled"
                :sending="interjectSending" :show-view="interjectable && !viewOnly && followSessionID === ''"
                :clear-signal="interjectSentSeq" @send="sendInterjection" @view="viewProgress"
              />
              <ChatHookContinue :compact="interjectable" :hide-view="interjectable && !viewOnly"
                :target="forkTarget" :busy="takingOver" :follow="followTarget"
                :following="following" :variant="viewOnly ? 'view' : 'hook'" :interject-reason="interjectReason"
                @view="viewProgress" @continue="continueOnComputer"
              />
            </template>
          </SessionChatPanel>
        </template>
      </div>
    </section>

    <!-- 窄屏对话页的侧栏抽屉（票 53）：同一个 ChatSidebar（两层钻取），
         首次打开才挂载，关闭只隐藏。 -->
    <div
      v-if="!isWide && sessionID !== '' && drawer.sidebarMounted.value"
      v-show="drawer.sidebarOpen.value"
      class="chat-workspace__drawer"
      data-testid="chat-drawer"
    >
      <div class="chat-workspace__drawer-overlay" data-testid="chat-drawer-overlay" @click="drawer.closeDrawer()"></div>
      <div class="chat-workspace__drawer-body">
        <ChatSidebar
          :current-id="sessionID"
          :refresh-token="listVersion"
          :agentID="agentID"
          @open="(id) => drawer.onDrawerOpen(id, openConversation)"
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

  // 主区：全高 flex 列——消息区吃掉剩余高度内部滚动，输入区贴底。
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

  // 加载骨架（票 55）：几根淡灰骨条，不再转圈。
  &__skeleton {
    flex: 1;
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
    padding: var(--sp-6) var(--sp-4);
  }

  &__bone {
    height: 14px;
    border-radius: var(--radius-sm);
    background: var(--surface-2);
    position: relative;
    overflow: hidden;

    &::after {
      content: '';
      position: absolute;
      inset: 0;
      background: linear-gradient(90deg, transparent, var(--border), transparent);
      animation: chat-workspace-shimmer 1.2s var(--ease) infinite;
    }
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
    // 票 55：遮罩压暗色走共享 token（--scrim）。
    background: var(--scrim);
  }

  &__drawer-body {
    position: relative;
    display: flex;
    width: 86%;
    max-width: 360px;
    height: 100%;
    background: var(--surface);
    border-right: 1px solid var(--border);
    border-radius: 0 var(--radius-lg) var(--radius-lg) 0;
    box-shadow: var(--shadow-lg);
    // 150ms 体系动效（票 55）；减少动态效果偏好下 --dur 归零，位移消失。
    animation: chat-drawer-in var(--dur) var(--ease);
  }

  &__chat {
    flex: 1;
    min-height: 0;
  }

  // 主区头部短编号 meta 小字（票 34）：安静等宽小字。
  &__key {
    flex-shrink: 0;
    font-size: var(--fs-12);
    color: var(--ink-3);
    font-family: var(--font-mono);
  }

  // 主区头部状态词（ui 评审修复 4）：随状态着色，安静小字档。
  &__state {
    flex-shrink: 0;
    font-size: var(--fs-12);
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
      color: var(--ink-3);
    }
  }

  // 窄屏单栏两态：侧栏与对话各占满整幅。
  @media (max-width: 899.98px) {
    &__body {
      padding: var(--sp-2) var(--sp-3) 0;
    }

    // 列表态（/chat）底部有全局标签栏：让出它的高度（共享 token，含
    // 栏高与呼吸空间——侧栏滚动列表的 padding-bottom 也从这里取）。
    &--list {
      height: calc(100dvh - var(--tabbar-height));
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

@keyframes chat-workspace-shimmer {
  from {
    transform: translateX(-100%);
  }
  to {
    transform: translateX(100%);
  }
}

@media (prefers-reduced-motion: reduce) {
  .chat-workspace__bone::after {
    animation: none;
  }
}
</style>
