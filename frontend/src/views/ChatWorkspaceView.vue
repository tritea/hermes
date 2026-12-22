<script setup lang="ts">
// 对话工作台（remote-agent 票 08 + 票 15；票 45 起侧栏即聊天工具的唯一
// 列表）。桌面（≥900px）双栏——左栏是聊天侧栏（ChatSidebar：页签、助手
// 列表、文件夹树、懒加载、动作面板），右栏是全高聊天主区
// （SessionChatPanel）。票 55 修订：桌面不再有“助手列 | 树列”三栏，侧栏
// 内部与手机完全同构的两层钻取（助手列表 → 该助手的树，返回键回列表）；
// 窄屏单栏两态（/chat 是侧栏占满，/chat/:id 只显示对话，返回键回 /chat；
// 对话页可拉出抽屉，票 53 的编排拆在 useChatDrawer）。
//
// 页内没有任何层级状态：列表与对话只由路由决定（agent 查询参数 + 会话 ID）。
// 票 68 统一成一种对话：composer 按详情 conversation 块的“谁在驱动”三选一
// （留话 / 直接发 / 在网页上继续），动作区在下方。
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { getClaudeSession } from '@/api/endpoints'
import type { SessionDetail } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import AppHeader from '@/components/AppHeader.vue'
import ChatComposer from '@/components/ChatComposer.vue'
import ChatComposerNotes from '@/components/ChatComposerNotes.vue'
import ChatConversationActions from '@/components/ChatConversationActions.vue'
import ChatEmptyHint from '@/components/ChatEmptyHint.vue'
import ChatInterjectComposer from '@/components/ChatInterjectComposer.vue'
import ChatStopHoldBanner from '@/components/ChatStopHoldBanner.vue'
import ChatModelSwitch from '@/components/ChatModelSwitch.vue'
import ChatSidebar from '@/components/ChatSidebar.vue'
import { offersModels } from '@/components/chatModelModel'
import EmptyState from '@/components/EmptyState.vue'
import SessionChatPanel from '@/components/SessionChatPanel.vue'
import { sessionDisplayName } from '@/components/chatWorkspaceModel'
import { rejectionOf, rejectionReasonKey } from '@/components/agentRejections'
import { useChatDrawer } from '@/views/useChatDrawer'
import { composerDisabledOf, headerStateOf } from '@/views/useChatHeader'
import { isListTurnSignal, touchesCurrentSession } from '@/views/chatTurnSignals'
import { useChatComposerMode } from '@/views/useChatComposerMode'
import { useChatContinueOnComputer } from '@/views/useChatContinueOnComputer'
import { useChatInterject } from '@/views/useChatInterject'
import { useChatSessionProxy } from '@/views/useChatSessionProxy'
import { useChatViewFollow } from '@/views/useChatViewFollow'
import { useChatWide } from '@/views/useChatWide'
import { useFullscreenActive } from '@/utils/fullscreen'
import { useRealtimeStore } from '@/stores/realtime'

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

// —— 宽窄断点（useChatWide：≥900 双栏，窄屏单栏两态）——
const isWide = useChatWide()

// —— 全屏状态（票 71 A）：模块级单例的响应式判定，根元素据此挂
// chat-workspace--fullscreen（正文列在全屏下放宽，见样式）。 ——
const fullscreenActive = useFullscreenActive()

// 双栏/两态的显示条件：桌面两栏都在；窄屏按是否选中会话二选一。
const showSide = computed(() => isWide.value || sessionID.value === '')
const showMain = computed(() => isWide.value || sessionID.value !== '')

// chatReady 不按来源 gate（票 15，spec 决策 21）：所有会话渲染同一面板。
const chatReady = computed(() => session.value !== null && !sessionMissing.value)

// —— 所属远程助手 / 签名判定 / 派生状态（useChatSessionProxy）——
const {
  proxies, loadProxies, signingState, refreshSigningState, sessionProxy,
  sessionPaused, agentOffline, driverState, driverAgentOnline,
} = useChatSessionProxy({ detail: () => session.value })

const { followSessionID, followTarget } = useChatViewFollow({
  detail: () => session.value, proxies: () => proxies.value ?? [], t, toast: showToast,
})

const chatPanel = ref<{ sendExternal: (text: string) => Promise<boolean> } | null>(null)

// 票 68：输入框形态、网页行 ID、成员行集合与发送编排（composer 槽与事件
// 匹配的唯一来源）；回显与异步拒绝由面板的 sendExternal 通道处理。
const {
  composerMode, webSessionID, permSessionIDs, rowIDs, isCurrentRow, sending: composerSending, draft, submit: onComposerSend, stop: onComposerStop, sendOrContinue,
} = useChatComposerMode({
  detail: () => session.value,
  sessionID: () => sessionID.value,
  proxies: () => proxies.value ?? [],
  signing: () => signingState.value,
  followTarget: () => followTarget.value,
  t,
  toast: showToast,
  onFollowed: (id) => { followSessionID.value = id },
  applyDetail: (detail) => {
    session.value = detail
    redirectCanonical(detail)
  },
  sendWithEcho: (text, send) => chatPanel.value?.sendExternal(text) ?? send(text),
})

// —— 插话（票 67）：只读形态且详情 interject.enabled 是唯一判据；出现与
// 禁用判定、气泡、留话、撤销、结束等待与事件收敛都在 useChatInterject。 ——
const {
  items: interjections, sending: interjectSending, ending: holdEnding, noteKey: interjectNoteKey,
  disabled: interjectDisabled, interjectable, sentSeq: interjectSentSeq,
  send: sendInterjection, revoke: revokeInterjection,
  endHold: endInterjectHold, onStreamEvent: onInterjectEvent, touchesNotice: interjectTouchesNotice,
} = useChatInterject({
  detail: () => session.value, followTarget: () => followTarget.value, proxies: () => proxies.value ?? [],
  chatReadOnly: () => composerMode.value === 'interject', t, toast: showToast, refreshDetail: refreshSessionQuiet,
})

// —— 在电脑上继续 / 复制一份继续（票 68）——
const {
  busy: actionBusy, canFork, continueOnComputer, forkOnComputer,
} = useChatContinueOnComputer({
  detail: () => session.value,
  sessionID: () => sessionID.value,
  proxies: () => proxies.value,
  t,
  toast: showToast,
  router,
})

// messagesSessionID 消息区读写的会话行：跟随行优先，其次网页行（票 68），最后当前行。
const messagesSessionID = computed(() => followSessionID.value || webSessionID.value || sessionID.value)

// 选中会话时拉代理面板快照；详情静默刷新（轮次信号）到达时同样重拉。
watch(
  () => [sessionID.value, session.value?.source, session.value?.state, session.value?.conversation?.agent_id] as const,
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

// mainState 主区头部状态词与着色键（useChatHeader；pending 权限优先给“等待审批”）。
const mainState = computed(() => headerStateOf(session.value, pendingPerms.value))

// mainTitle 主区标题（票 34 降级；票 72 统一名字规则）：显式标题 → 详情
// conversation 块的 last_prompt → 展示名；未选会话时用列表页标题。
const mainTitle = computed(() => {
  const detail = session.value
  if (sessionID.value === '' || detail === null) return t('sessions.title')
  return sessionDisplayName(detail, detail.conversation?.last_prompt ?? '')
})

// mainShortKey 头部 meta 小字的短编号（票 34）：缺省不渲染。
const mainShortKey = computed(() => (sessionID.value === '' ? '' : (session.value?.short_key ?? '')))

// —— 票 58：对话头部的模型切换 ——
// showModelSwitch：远程会话（代理行、非只读跟随行）且该助手有清单才出
// 芯片；芯片出现时短编号让位（390px 下头部放得下：模型 + 状态 + 全屏）。
// 离线时若这段对话已有模型取值，保留芯片显示标签（组件置禁用并提示）；
// 从未上报过清单的助手仍不渲染（今天的头部）。
const hasSessionModelChoice = computed(
  () => (session.value?.model ?? '') !== '' || (session.value?.effort ?? '') !== '',
)
const showModelSwitch = computed(
  () =>
    session.value?.source === 'agent' &&
    session.value?.view_only !== true &&
    offersModels(sessionProxy.value) &&
    (!agentOffline.value || hasSessionModelChoice.value),
)
// modelSwitching 是切换在途：芯片加载态 + 面板确定键禁用 + 发送键禁用
// （避免用旧取值签名的消息与已更新的行对不上）。
const modelSwitching = ref(false)

// composerDisabled 输入区禁用条件（useChatHeader：与 ChatComposerNotes 的提示对应）。
const composerDisabled = computed(() => composerDisabledOf(session.value, signingState.value.blocked, sessionPaused.value, modelSwitching.value, composerMode.value))

// composerHintKey 发不了话形态的小提示键（票 71 B）：没有可用助手 →
// noAgent；留话形态没装 hook → noHook；所属远程助手离线 → 离线说明。
// 可正常发送的形态给空串——输入框上方的提示交给 ChatComposerNotes
// （回显、未送达、暂停/未配对等语义不动）。
const composerHintKey = computed<string>(() => {
  if (composerMode.value === 'none') return 'chatConversation.noAgent'
  if (composerMode.value === 'interject' && !interjectable.value) return 'chatInterject.noHook'
  if (!driverAgentOnline.value) return 'chatConversation.stateOfflineNote'
  return ''
})

// notesAgentOffline 传给 ChatComposerNotes 的离线开关（票 71 B）：发不了
// 话时离线说明已收敛成上方一行小提示，ChatComposerNotes 的同义离线行不再
// 重复渲染；其余形态照旧透传。
const notesAgentOffline = computed(() => agentOffline.value && composerHintKey.value === '')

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

// redirectCanonical 票 68：任一成员行都能打开；详情给出规范行 ID 后跳到规范地址（保留查询参数）。
function redirectCanonical(detail: SessionDetail): void {
  const canonical = detail.conversation?.id ?? ''
  if (canonical !== '' && canonical !== sessionID.value) {
    void router.replace({ path: `/chat/${canonical}`, query: { ...route.query } })
  }
}

// loadSession 拉选中会话的详情：切会话先回未加载态；每个 await 后比对
// 请求时的 ID 与当前 sessionID，迟到的回应直接丢弃。
async function loadSession(): Promise<void> {
  session.value = null
  sessionMissing.value = false
  sessionLoadFailed.value = false
  pendingPerms.value = 0
  // 换对话时放弃上一个会话的切换在途标记（迟到的回应由 onModelSwitched
  // 的 id 守卫丢弃）。
  modelSwitching.value = false
  const requestedID = sessionID.value
  if (requestedID === '') return
  try {
    const detail = await getClaudeSession(requestedID)
    if (sessionID.value !== requestedID) return
    session.value = detail
    await refreshSigningState()
    if (sessionID.value !== requestedID) return
    redirectCanonical(detail)
  } catch (err) {
    if (sessionID.value !== requestedID) return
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
    if (sessionID.value === id) {
      session.value = detail
      redirectCanonical(detail)
    }
  } catch (err) {
    if (sessionID.value !== id) return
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
  seenEventSeq = realtime.lastSeq
  void loadSession()
  window.addEventListener('popstate', drawer.onPopState)
  proxyPoll = setInterval(() => {
    if (sessionID.value !== '') void loadProxies().then(refreshSigningState)
  }, 15000)
})

onBeforeUnmount(() => {
  window.removeEventListener('popstate', drawer.onPopState)
  if (proxyPoll !== null) clearInterval(proxyPoll)
  proxyPoll = null
})

// 宽度跨过断点时收起抽屉：宽屏侧栏常驻，抽屉不该留着。
watch(isWide, (wide) => {
  drawer.collapseOnWide(wide)
})

// 路由参数变化（点行切换/返回列表）：清草稿并重拉选中会话的详情。
watch(sessionID, () => {
  draft.value = ''
  void loadSession()
})

// 轮次信号（决策 15）：本对话成员行的事件重拉详情与列表；列表态看全局轮次
// 信号；拒绝事件 toast（票 27）。匹配规则在 chatTurnSignals（票 68 按成员
// 行集合）；插话的事件收敛（instruction.updated 原地替换、挂起提醒重拉
// 详情）逐条交给组合式函数。
watch(
  () => realtime.lastSeq,
  () => {
    const fresh = realtime.events.filter((ev) => typeof ev.seq === 'number' && ev.seq > seenEventSeq)
    seenEventSeq = realtime.lastSeq
    const signalCtx = { rowIDs: rowIDs.value, interjectNotice: interjectTouchesNotice }
    if (fresh.some((ev) => touchesCurrentSession(ev, signalCtx))) {
      void refreshSessionQuiet()
      listVersion.value += 1
    } else if (sessionID.value === '' && fresh.some(isListTurnSignal)) {
      listVersion.value += 1
    }
    for (const ev of fresh) {
      onInterjectEvent(ev)
      if (ev.type !== StreamEventType.AgentSessionRejected) continue
      if (!isCurrentRow(ev)) continue
      const rejection = rejectionOf(ev.payload)
      if (rejection === null) continue
      // 页面首次加载追平的历史事件只补数据，不弹旧提示。
      if (realtime.isReplay(ev)) continue
      showToast(t('sessions.chatSessionRejected', { reason: t(rejectionReasonKey(rejection.code)) }))
    }
  },
)
</script>

<template>
  <div
    class="chat-workspace"
    :class="{ 'chat-workspace--list': !isWide && sessionID === '', 'chat-workspace--fullscreen': fullscreenActive }"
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
            v-if="mainState.key !== null"
            class="chat-workspace__state"
            :class="`chat-workspace__state--${mainState.className}`"
            data-testid="chat-main-state"
          >{{ t(mainState.key) }}</span>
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
               约定）。票 68：composer 槽由工作台按“谁在驱动”三选一渲染。 -->
          <SessionChatPanel
            ref="chatPanel"
            :key="sessionID"
            class="chat-workspace__chat"
            full-height
            :sessionID="sessionID"
            :messagesSessionID="messagesSessionID"
            :permSessionIDs="permSessionIDs"
            :external-send="sendOrContinue"
            :running="session?.state === 'running'"
            :ended="session?.state === 'ended'"
            :remote="session?.source === 'agent'"
            :read-only="composerMode !== 'send'"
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
            <template #composer>
              <!-- 票 71 B：发不了话的形态（没有可用助手、没装 hook、远程助手
                   离线）收敛成输入框上方一行小提示——单行省略号截断，不再与
                   下方的大段说明叠成一块；可正常发送的形态不渲染。 -->
              <p v-if="composerHintKey !== ''" class="chat-workspace__hint" data-testid="composer-hint">{{ t(composerHintKey) }}</p>
              <!-- 票 68：电脑上在跑/等你回话 → 留话；网页上在跑 → 直接发；都没在跑
                   → 在网页上继续（同一个 ChatComposer，占位与发送文案换掉）。 -->
              <template v-if="composerMode === 'interject'">
                <ChatInterjectComposer v-if="interjectable" :note-key="interjectNoteKey"
                  hint-key="chatInterject.noteNoApproval"
                  :disabled="interjectDisabled || !driverAgentOnline" :sending="interjectSending"
                  :clear-signal="interjectSentSeq" @send="sendInterjection"
                />
              </template>
              <template v-if="composerMode === 'send' || composerMode === 'continue_web'">
                <ChatComposerNotes :paused="sessionPaused" :signing="signingState"
                  :ended="session?.state === 'ended' && !(composerMode === 'continue_web' && session?.source !== 'agent')"
                  :remote="session?.source === 'agent'" :agent-offline="notesAgentOffline" :running="session?.state === 'running'" />
                <ChatComposer
                  v-model="draft"
                  :disabled="composerDisabled"
                  :running="session?.state === 'running'"
                  :ended="session?.state === 'ended'"
                  :sending="composerSending"
                  :placeholder="composerMode === 'continue_web' ? t('chatConversation.continueOnWebPlaceholder') : ''"
                  :send-label="composerMode === 'continue_web' ? t('chatConversation.continueOnWeb') : ''"
                  @send="onComposerSend"
                  @stop="onComposerStop"
                />
              </template>
              <ChatConversationActions
                :mode="composerMode"
                :driver="driverState"
                :can-fork="canFork"
                :busy="actionBusy"
                @continue-computer="continueOnComputer"
                @fork="forkOnComputer"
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

  // 全屏（票 71 A）：整页全屏时正文列放宽到占满——屏幕变大后两侧不再大片
  // 留白。列的 720px 居中限宽在面板 scoped 样式里（票 55 定稿），这里经
  // :deep 下钻放开；内边距在列自身规则里保留，退出全屏即恢复限宽。
  &--fullscreen {
    :deep(.session-chat__col) {
      max-width: none;
    }
  }

  // 发不了话的小提示（票 71 B）：输入框上方一行小字，超长省略号截断，
  // 不再叠出大块说明；明暗口径与动作区说明一致（不浅于第三档灰）。
  &__hint {
    margin: 0 0 var(--sp-1);
    font-size: var(--fs-12);
    color: var(--ink-3);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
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
