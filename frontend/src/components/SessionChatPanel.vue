<script setup lang="ts">
// 会话详情的“对话”页签（remote-agent 票 04，spec 3.5/5）：仅远程会话
// 显示（页签显隐由 SessionDetailView 按 session.source 把关）。消息流按
// seq 升序渲染；REST 按 after=本地最大 seq 增量拉（循环翻到 has_more=
// false），agent.message 只是一条轻量信号（载荷只有 claude_session_id 与
// max_seq，不含正文）——正文一律回拉接口，服务端是消息的唯一权威。
// 发送走 POST /sessions/{id}/messages：回合中发送由服务端并入当前轮
// （steering）。票 10 起发送有本地回显（乐观 UI）：副本标“发送中”，
// 服务端回放到达后按文本+水位对账转“已送达”，失败标“发送失败”可就地
// 重发——对账纯逻辑在 chatEchoModel，这里只编排。
//
// 实时监听与 SessionDetailView 的时间线同一模式（watch realtime store 的
// lastSeq，按事件序号去重），不新增 store：消息是会话维度的分页状态，不
// 是收件箱那样的全局投影。流式增量（remote-agent 票 08，agent.delta）在
// 同一条监听里累积成临时气泡——不落库，agent.message 回拉完成后清空，
// 终稿以持久化消息为准。
//
// 权限审批卡（remote-agent 票 09，spec 决策 13）：挂载拉一次本会话的
// pending 列表 + 近期已决策痕迹（用户离开期间发生的过程，system 行插回
// 消息流），此后 request.created/updated 事件驱动——事件载荷是请求摘要
// 视图（带 session 块），本会话才入卡片列表，不需要额外拉详情对会话；
// 正文（工具输入代码块）另拉一次详情。决策提交既有 REST，成功本地转已
// 决策态，request.updated 到达后再对账。pending 数量经 pendingChange 上
// 报父层：会话头部“等待审批”徽标优先于 running（spec 决策 13）。
//
// composer 槽（remote-agent 票 15，spec 决策 21）：痕迹拉取/消息拉取按
// 会话行 ID 工作，hook 会话同样成立；输入端以具名插槽交给调用方替换。
// 票 48 A 起 hook 来源的对话是只读的（readOnly）：消息区照常渲染历史、
// 工具步骤行与轮次结束行，输入框/发送/停止不出现；调用方在 composer 槽
// 放说明与“在电脑上继续”（接管）。票 51：审批保留——hook 路径的 Claude
// Code 阻塞在 PreToolUse 等 Hermes 的答复，网页不批那台电脑就一直停着；
// 只读只去掉远程操控，不摘审批（这些请求没有代理挑战，决策无签名提交）。
//
// 停止键（remote-agent 票 21，spec 决策 33）：会话 running 时停止键出现
// （方块停止图标，claude code 同款）；点击 POST /sessions/{id}/interrupt
// 只打断当前生成（进程保留），乐观清掉“正在生成”指示，等轮次状态事件
// 收敛（running→false）后停止键消失；失败 toast 可重试。非运行态不显示
// 停止键。票 32（对话即队列）：生成中不再隐藏发送键——发送与停止并排，
// 输入框始终可用；生成中发送照常走 POST /sessions/{id}/messages（服务端
// 并入当前轮），回显对账后标“已并入当前轮”。
//
// ended 语义（票 32 追加）：remote=true 的远程会话“已结束”只是这一轮的
// 句点——message.send 服务端自动续开原对话（spec 3 决策 6），composer 不
// 因此禁用；助手离线时给“上线后自动继续”提示（agentOffline 由工作台按
// 代理快照计算），在线时不插提示（发送即自然续开）。hooks 会话（remote
// 缺省 false）维持既有禁用形态。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { interruptSession, listSessionMessages, sendSessionMessage } from '@/api/endpoints'
import type { AgentMessage, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import ChatPermissionCard from '@/components/ChatPermissionCard.vue'
import { traceLabelKey } from '@/components/chatPermissions'
import { failPendingEcho, makeEcho, reconcileEchoes } from '@/components/chatEchoModel'
import type { ChatEcho } from '@/components/chatEchoModel'
import { rejectionOf, rejectionReasonKey } from '@/components/agentRejections'
import type { AgentRejection } from '@/components/agentRejections'
import { buildTimelineItems, isStoppedMarker, turnEndOf } from '@/components/chatTimeline'
import type { TimelineItem } from '@/components/chatTimeline'
import { toolStepOfMessage } from '@/components/chatToolSteps'
import type { ToolStep } from '@/components/chatToolSteps'
import EmptyState from '@/components/EmptyState.vue'
import MarkdownBody from '@/components/MarkdownBody.vue'
import { useChatPermCards } from '@/components/useChatPermCards'
import { useRealtimeStore } from '@/stores/realtime'
import { commandAuth } from '@/security/sessionSigning'
import type { ProxySigningState } from '@/security/sessionSigning'
import { SIGN_ACTION_SEND } from '@/security/signing'

// ended 由会话详情按 session.state 传入：已结束的会话不再接受输入（服务端
// 也不会再开新回合），面板据此禁用发送并给一行提示。fullHeight 是工作台
// 形态（remote-agent 票 08）：消息区吃掉容器剩余高度内部滚动、输入区贴底
// （页签里维持 60vh 的内嵌形态）。
const props = withDefaults(
  defineProps<{
    sessionID: string
    running: boolean
    ended?: boolean
    fullHeight?: boolean
    // 票 24：所在助手的签名要求与本地配对状态（blocked 时禁用发送）。
    signing?: ProxySigningState
    // 票 24：会话工作目录——message.send 的签名载荷要绑 cwd（代理按它自动
    // 续开，cwd 对不上会被本机验签拒绝）。缺省空串，调用方应从会话详情带入。
    cwd?: string
    // 票 27：所在远程助手在本机暂停（急停）——显示提示条并禁用发送；
    // 查看历史、拒绝、停止不受限。
    paused?: boolean
    // 票 32 追加：会话来源是远程助手（source=agent）。远程会话的 ended
    // 不再禁用 composer（服务端经 message.send 自动续开）；hooks 会话
    // （缺省 false）维持既有禁用形态。
    remote?: boolean
    // 票 32 追加：所在远程助手当前离线（工作台按代理快照计算）。仅与
    // ended+remote 组合生效——给“上线后自动继续”提示，不在线状态本身
    // 不拦发送（服务端会按 409/拒收回话，票 27 的失败链路兜底）。
    agentOffline?: boolean
    // 票 48 A：只读（hook 来源的本机记录）。消息区照常，输入、发送、停止
    // 与审批动作不渲染；工作台在 composer 槽放说明与接管入口。
    readOnly?: boolean
  }>(),
  {
    ended: false,
    fullHeight: false,
    cwd: '',
    paused: false,
    remote: false,
    agentOffline: false,
    readOnly: false,
    signing: () => ({ proxyFP: '', requireSigned: '', paired: false, blocked: false, needsHTTPS: false }),
  },
)

// pendingChange 向父层上报本会话 pending 权限数量：工作台头部据此显示
// “等待审批”徽标（优先于 running）。决策后归零时同样上报。
const emit = defineEmits<{ pendingChange: [count: number] }>()

// composerDisabled 输入与发送键的禁用条件（票 32 扩展）：会话“已结束”
// 只对本机 hooks 会话禁用——远程会话的 ended 只是这一轮的句点，服务端
// 经 message.send 自动续开原对话（spec 3 决策 6），本地助手重启把未完
// 会话标 ended 后用户仍要能继续说话（用户实测痛点）。签名被阻与助手
// 暂停照旧禁用（这两者是“发了也发不出去”的硬前提）。
const composerDisabled = computed(
  () => (props.ended && !props.remote) || props.signing.blocked || props.paused,
)

const { t } = useI18n({ useScope: 'global' })
const realtime = useRealtimeStore()

// MESSAGE_PAGE_LIMIT 是契约的单页大小（spec 3.5：limit=100）；翻页循环
// 恒用同一页大小，页数由 has_more 决定。
const MESSAGE_PAGE_LIMIT = 100

// BOTTOM_THRESHOLD 是“仍在底部”的容差（约 80px）：小于它视为用户没有
// 上翻，新消息到达时自动跟随；超过则尊重用户当前的阅读位置。
const BOTTOM_THRESHOLD = 80

const messages = ref<AgentMessage[]>([])
const loaded = ref(false)
const loadFailed = ref(false)
const lastSeq = ref(0)
const draft = ref('')
const sending = ref(false)
const streamRef = ref<HTMLElement | null>(null)
// stickToBottom 由消息流的 scroll 事件维护：只有贴底时才自动滚动，上翻
// 查看历史时不被新消息强行拉回。初始视为贴底（首拉完成要滚到最新）。
const stickToBottom = ref(true)

// sortedMessages 渲染顺序：seq 升序。复制后排序，不重排原数组（接口
// 已按升序回，这里是对乱序回包的防御）。
const sortedMessages = computed(() => [...messages.value].sort((a, b) => a.seq - b.seq))

// —— 发送回显（remote-agent 票 10，spec 决策 14）——
// echoes 是待对账的本地副本：发送即上屏（sending），服务端回放到达后
// 转 sent（已送达）并顶替同 seq 的持久化行（不重复），失败转 failed
// （可就地重发）。对账纯逻辑在 chatEchoModel（单测钉住），这里只编排。
const echoes = ref<ChatEcho[]>([])

// —— 流式气泡（remote-agent 票 08，agent.delta 契约）——
// delta 不落库：text 是增量片段，按 (stream_id||'noid')+':'+block_index
// 累积成临时的 assistant 气泡；agent.message 触发的增量拉取完成后再清空，
// 终稿以持久化消息为准（服务端是消息的唯一权威，前端不做本地插值的同一
// 原则）。切换会话由 :key 重挂清空，卸载随实例销毁。

interface StreamingBubble {
  key: string
  text: string
}

const streaming = ref<StreamingBubble[]>([])

// DeltaPiece 是宽松解析后可信的片段：只有字段齐且类型对才产出。
interface DeltaPiece {
  streamKey: string
  text: string
}

// deltaOf 宽松解析一条 agent.delta：载荷按普通对象收，键缺失/类型不对
// （含 claude_session_id 不属于本会话）返回 null，事件整体忽略——与
// isAgentMessageForSession 同一防御风格，坏载荷不触发渲染也不报错。
function deltaOf(ev: StreamEvent, sessionID: string): DeltaPiece | null {
  if (ev.type !== StreamEventType.AgentDelta) return null
  if (ev.payload === null || typeof ev.payload !== 'object') return null
  const payload = ev.payload as Record<string, unknown>
  if (payload.claude_session_id !== sessionID) return null
  if (typeof payload.block_index !== 'number') return null
  if (typeof payload.text !== 'string') return null
  const streamID = typeof payload.stream_id === 'string' && payload.stream_id !== '' ? payload.stream_id : 'noid'
  return { streamKey: `${streamID}:${payload.block_index}`, text: payload.text }
}

// applyDelta 把增量并进气泡：新键追加一条，旧键拼接文本；全程新数组新
// 对象，不改原引用（不可变约定）。
function applyDelta(key: string, text: string): void {
  const index = streaming.value.findIndex((bubble) => bubble.key === key)
  if (index === -1) {
    streaming.value = [...streaming.value, { key, text }]
    return
  }
  streaming.value = streaming.value.map((bubble, at) => (at === index ? { ...bubble, text: bubble.text + text } : bubble))
}

function clearStreaming(): void {
  streaming.value = []
}

// isEmpty 只在“拉完且确实没有内容（消息/回显/痕迹/卡）、也没有进行中的
// 流”时为真：首拉未完成不闪空态；首条回答正在流式到达时空态让位给气泡。
const hasTimelineContent = computed(
  () => sortedMessages.value.length > 0 || permTraces.value.length > 0 || echoes.value.length > 0,
)
const isEmpty = computed(
  () => loaded.value && !hasTimelineContent.value && permCards.value.length === 0 && streaming.value.length === 0,
)

// streamingVolume 流式内容的总量：delta 高频到达，观察总量一个信号即可，
// 贴底时跟随到最新片段。
const streamingVolume = computed(() => streaming.value.reduce((sum, bubble) => sum + bubble.text.length, 0))

// appendMessages 合并一页新消息：按 seq 去重（翻页与事件触发可能交叠），
// 全部新数组，不改原引用。
function appendMessages(incoming: AgentMessage[]): void {
  const known = new Set(messages.value.map((m) => m.seq))
  const fresh = incoming.filter((m) => !known.has(m.seq))
  if (fresh.length === 0) return
  messages.value = [...messages.value, ...fresh]
  lastSeq.value = fresh.reduce((max, m) => Math.max(max, m.seq), lastSeq.value)
}

// reconcileEchoesNow 把已落库的消息对到回显副本上（票 10）：在每次拉取
// 成功后调用；副本转“已送达”时顶替同 seq 的持久化行（渲染层处理），发
// 送到已结束会话的副本走代理自动续开，此刻给一次性提示。
function reconcileEchoesNow(): void {
  const before = echoes.value
  const next = reconcileEchoes(before, messages.value)
  if (next === before) return
  echoes.value = next
  for (let i = 0; i < next.length; i++) {
    const echo = next[i]
    if (echo === undefined || echo.status !== 'sent') continue
    const previous = before[i]
    if (previous?.status === 'sending' && echo.wasEnded) {
      showToast(t('sessions.chatAutoResumed'))
    }
  }
}

// distanceToBottom 计算消息流距底距离；非滚动容器（内容不足一屏）时
// scrollHeight 与 clientHeight 相等，距底为 0，同样按“贴底”处理。
function distanceToBottom(el: HTMLElement): number {
  return el.scrollHeight - el.scrollTop - el.clientHeight
}

// onStreamScroll 只在用户滚动时更新贴底判断：上翻超过阈值后暂停自动跟随。
function onStreamScroll(): void {
  const el = streamRef.value
  if (el === null) return
  stickToBottom.value = distanceToBottom(el) <= BOTTOM_THRESHOLD
}

// scrollStreamToBottom 平滑滚到底。jsdom 等环境可能没有 Element.scrollTo，
// 做存在性防御后退化成直接写 scrollTop，避免测试/旧浏览器里抛错。
function scrollStreamToBottom(): void {
  const el = streamRef.value
  if (el === null) return
  const top = el.scrollHeight
  if (typeof el.scrollTo === 'function') {
    el.scrollTo({ top, behavior: 'smooth' })
    return
  }
  el.scrollTop = top
}

// pullChain 把所有拉取串成一条链：翻页循环与事件触发的增量拉可能并发，
// 排队执行保证每次 after=lastSeq 用的都是当时的最新值，也不会乱序合并。
let pullChain: Promise<void> = Promise.resolve()

// pullOnce 从 after=lastSeq 拉到 has_more=false；整页都是重复消息且 seq
// 没推进时收手，防服务端分页异常时无限空转。成功才算加载完成——失败的
// 空态不能伪装成“还没有消息”。
async function pullOnce(): Promise<void> {
  for (;;) {
    const page = await listSessionMessages(props.sessionID, lastSeq.value, MESSAGE_PAGE_LIMIT)
    const before = lastSeq.value
    appendMessages(page.messages)
    if (!page.has_more || lastSeq.value === before) break
  }
  reconcileEchoesNow()
  loaded.value = true
}

// enqueuePull 排一次拉取。opts.clearStreamingAfter：agent.message 触发的
// 拉取在成功后清空流式气泡（终稿已入库，气泡完成使命）；首拉不带这个
// 选项——挂载初拉与首轮 delta 可能交叠，此时流还在进行中。拉取失败不清
// （气泡可能还没落库，清了就白屏）。首拉失败必须进入可重试的错误态——
// 否则 loaded 永远为 false，页面会一直转圈；增量失败则保留已渲染的消息
// （下一轮事件再来时续拉），只做一次轻提示。
function enqueuePull(opts: { clearStreamingAfter?: boolean } = {}): void {
  const clearAfter = opts.clearStreamingAfter === true
  pullChain = pullChain
    .then(pullOnce)
    .then(() => {
      if (clearAfter) clearStreaming()
    })
    .catch((err: unknown) => {
      if (loaded.value) {
        showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
        return
      }
      loadFailed.value = true
    })
}

// retryLoad 重新排队首拉：清掉错误态回到 loading，失败的页（lastSeq 未
// 推进或只拉了部分）会从当前 after 续上。
function retryLoad(): void {
  loadFailed.value = false
  enqueuePull()
}

// isAgentMessageForSession 只认本会话的 agent.message：载荷按普通对象收
// （信号只有两个键），字段不齐就忽略，不让坏载荷触发拉取。
function isAgentMessageForSession(ev: StreamEvent): boolean {
  if (ev.type !== StreamEventType.AgentMessage) return false
  if (ev.payload === null || typeof ev.payload !== 'object') return false
  const payload = ev.payload as Record<string, unknown>
  return payload.claude_session_id === props.sessionID
}

// rejectionOfEvent 只认本会话的代理拒绝事件（票 27）：载荷 {claude_session_id,
// code}，未知码已收敛 internal，坏载荷返回 null（不触发 UI）。
function rejectionOfEvent(ev: StreamEvent, type: string): AgentRejection | null {
  if (ev.type !== type) return null
  const rejection = rejectionOf(ev.payload)
  if (rejection === null || rejection.sessionID !== props.sessionID) return null
  return rejection
}

// rejectReasonText 原因码 → 白话文案（i18n）。
function rejectReasonText(code: string): string {
  return t(rejectionReasonKey(code))
}

// —— 权限卡的装配（remote-agent 票 09）——
// IO 编排在 useChatPermCards（拉取/决策/事件并卡），时间线合成在
// chatTimeline（纯函数）。这里只接线：pending 数量上报父层（工作台头部
// “等待审批”徽标的数据源）。
const {
  permCards,
  permTraces,
  denyOnTimeout,
  pendingPermCards,
  pendingCount,
  decidePerm,
  loadPermCards,
  loadPermTraces,
  loadDenyPolicy,
  onStreamEvent,
  watchPendingCount,
} = useChatPermCards({ sessionID: () => props.sessionID })

watchPendingCount((count) => emit('pendingChange', count))

// timelineItems 渲染序列：消息（seq 升序）+ 审批痕迹/已决策卡（按
// created_at 插回消息流之间，决策后的卡随流上滚）+ 未对账的回显副本
// （永远在最新处）。合成逻辑在 chatTimeline.buildTimelineItems（纯函数）。
const timelineItems = computed(() =>
  buildTimelineItems(sortedMessages.value, echoes.value, permCards.value, permTraces.value),
)

// —— 工具步骤行（remote-agent 票 11，spec 决策 16）——
// 工具调用/结果是“过程”不是正文：识别（前缀契约）在 chatToolSteps 纯函数
// （单测钉住），这里只查表与维护折叠态。

// stepOf 取某条时间线消息的步骤视图（非步骤消息返回 null）。
function stepOf(item: TimelineItem): ToolStep | null {
  return item.kind === 'message' ? toolStepOfMessage(item.msg) : null
}

// stepCallOf / stepResultOf 是模板友好的收窄视图：判别联合在模板表达式里
// 无法跨插值收窄，这里按 kind 拆开，字段访问不再报“属性不存在”。
function stepCallOf(item: TimelineItem): { toolName: string; rest: string } | null {
  const step = stepOf(item)
  return step?.kind === 'call' ? { toolName: step.toolName, rest: step.rest } : null
}

function stepResultOf(item: TimelineItem): { isError: boolean; rest: string } | null {
  const step = stepOf(item)
  return step?.kind === 'result' ? { isError: step.isError, rest: step.rest } : null
}

// expandedResults 记录已展开的工具结果行（按 seq）：默认折叠——完整结果
// 不该把对话刷满，点击行展开后才经 MarkdownBody 渲染（消毒面不变）。全程
// 新 Set，不改原引用（不可变约定）。
const expandedResults = ref<Set<number>>(new Set())

// turnEndCopy 取“本轮结束”系统行的收敛文案（票 34，spec 决策 42；票 39 起
// 用户主动停止的轮次有专门文案）：服务端 result 行收敛成一句话，原文进悬浮
// title；非轮末系统行返回空串，模板按原文渲染（解析纯函数在 chatTimeline，
// 单测可直连）。
function turnEndCopy(text: string): string {
  const view = turnEndOf(text)
  if (view === null) return ''
  return view.stopped
    ? t('sessions.chatTurnEndStopped', { duration: view.duration })
    : t('sessions.chatTurnEnded', { duration: view.duration })
}

function toggleResult(seq: number): void {
  const next = new Set(expandedResults.value)
  if (next.has(seq)) {
    next.delete(seq)
  } else {
    next.add(seq)
  }
  expandedResults.value = next
}

function isResultExpanded(seq: number): boolean {
  return expandedResults.value.has(seq)
}

// 只对挂载之后新到的事件反应：挂载本身会从 after=0 全量拉平，历史事件
// 不需要再拉一次（SessionDetailView 的时间线同一初始化次序）。delta 走
// 专列计数，与 seq 主道互不相干。
let seenEventSeq = 0
let seenDeltaCount = 0

onMounted(() => {
  seenEventSeq = realtime.lastSeq
  seenDeltaCount = realtime.deltaCount
  enqueuePull()
  void loadPermCards()
  void loadPermTraces()
  void loadDenyPolicy()
})

onBeforeUnmount(() => {
  emit('pendingChange', 0)
})

// 流式增量（票 08）：delta 专列按计数差取尾部新条目，并进本会话的气泡。
// 计数差取尾法在专列被 cap 裁剪时仍取到“这次新增的”那几条（新增条目
// 恒在尾部）；真被挤掉的片段由终稿补全，无损正确性。
watch(
  () => realtime.deltaCount,
  () => {
    const fresh = realtime.deltas.slice(realtime.deltas.length - (realtime.deltaCount - seenDeltaCount))
    seenDeltaCount = realtime.deltaCount
    for (const ev of fresh) {
      const delta = deltaOf(ev, props.sessionID)
      if (delta !== null) applyDelta(delta.streamKey, delta.text)
    }
  },
)

// 序列事件：agent.message 触发增量拉取并在成功后清气泡；request.created/
// updated 驱动权限卡（票 09，事件载荷是摘要视图，本会话才入卡）；其余
// 序列事件与本面板无关。
watch(
  () => realtime.lastSeq,
  () => {
    const fresh = realtime.events.filter((ev) => typeof ev.seq === 'number' && ev.seq > seenEventSeq)
    seenEventSeq = realtime.lastSeq
    if (fresh.some(isAgentMessageForSession)) enqueuePull({ clearStreamingAfter: true })
    for (const ev of fresh) {
      onStreamEvent(ev)
      // 票 27：远程助手拒绝 message.send——仍在等回执的回显转“未送达：
      // <原因>”（不会再有回放行到达，不能继续假装发送中）。
      const rejection = rejectionOfEvent(ev, StreamEventType.AgentMessageRejected)
      if (rejection !== null) {
        echoes.value = failPendingEcho(echoes.value, rejection.code)
        showToast(t('sessions.chatEchoRejectedToast', { reason: rejectReasonText(rejection.code) }))
      }
    }
  },
)

// 新内容渲染后（flush: 'post' 保证 DOM 已更新）在贴底时跟随到最底。首拉
// 完成与增量拉取都会经过这里；上翻历史的用户 stickToBottom=false，不抢
// 滚动位置。流式片段的高频到达走下面同一个门槛，不逐条观察。
watch(
  () => timelineItems.value.length,
  () => {
    if (!stickToBottom.value) return
    scrollStreamToBottom()
  },
  { flush: 'post' },
)

watch(streamingVolume, () => {
  if (!stickToBottom.value) return
  scrollStreamToBottom()
}, { flush: 'post' })

// —— 发送（remote-agent 票 10）：回显先行，POST 失败转“发送失败”可重发——

// resendEcho 重发一条失败的副本：回到 sending 等 POST 结果，再失败继续
// 标 failed（轻提示）。同一时间只允许一次在途（sending 门）。
async function resendEcho(echo: ChatEcho): Promise<void> {
  if (echo.status !== 'failed' || sending.value) return
  sending.value = true
  echoes.value = echoes.value.map((it) => (it.id === echo.id ? { ...it, status: 'sending' as const } : it))
  try {
    const auth = await commandAuth(props.signing, SIGN_ACTION_SEND, {
      cwd: props.cwd,
      session_row_id: props.sessionID,
      text: echo.text,
    })
    if (auth === undefined) await sendSessionMessage(props.sessionID, echo.text)
    else await sendSessionMessage(props.sessionID, echo.text, auth)
  } catch (err) {
    echoes.value = echoes.value.map((it) => (it.id === echo.id ? { ...it, status: 'failed' as const } : it))
    showToast(err instanceof ApiError ? err.message : t('sessions.chatSendFailed'))
  } finally {
    sending.value = false
  }
}

// dismissEcho 撤下一条失败副本（消息没有送达，本地提示行失去意义）。
function dismissEcho(echo: ChatEcho): void {
  echoes.value = echoes.value.filter((it) => it.id !== echo.id)
}

// send 发送当前输入：空串直接忽略；先上屏回显副本（发送中），再等 POST
// 结果——失败副本标“发送失败”允许就地重发；服务端回放到达后对账转
// “已送达”（发到已结束会话走代理自动续开，送达时给一次性提示）。
async function send(): Promise<void> {
  const text = draft.value.trim()
  if (text === '' || sending.value) return
  sending.value = true
  // wasRunning 记发送时会话是否正在生成（票 32）：对账送达后回显标
  // “已并入当前轮”，与普通“已送达”区分。
  const echo = makeEcho(nextEchoID(), text, lastSeq.value, props.ended, props.running)
  echoes.value = [...echoes.value, echo]
  draft.value = ''
  try {
    const auth = await commandAuth(props.signing, SIGN_ACTION_SEND, {
      cwd: props.cwd,
      session_row_id: props.sessionID,
      text,
    })
    if (auth === undefined) await sendSessionMessage(props.sessionID, text)
    else await sendSessionMessage(props.sessionID, text, auth)
  } catch (err) {
    echoes.value = echoes.value.map((it) => (it.id === echo.id ? { ...it, status: 'failed' as const } : it))
    showToast(err instanceof ApiError ? err.message : t('sessions.chatSendFailed'))
  } finally {
    sending.value = false
  }
  // 发送成功后如果仍在底部，保持视野在最新位置（回显副本已在列）。
  if (stickToBottom.value) {
    await nextTick()
    scrollStreamToBottom()
  }
}

// nextEchoID 生成本地回显副本的 ID：crypto.randomUUID 不可用时退化为
// 计数器（jsdom/旧内核），同会话内不重复即可。
let echoCounter = 0
function nextEchoID(): string {
  echoCounter += 1
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `echo-${crypto.randomUUID()}`
  }
  return `echo-${echoCounter}-${Date.now()}`
}

// —— 停止生成（remote-agent 票 21，spec 决策 33）——

// stopping 是 interrupt 请求的在途门（防重复提交）；stopRequested 是乐观
// 收敛标记：点击即置位——“正在生成”指示立刻消失（不等状态事件），待
// running prop 随状态事件收敛（轮次信号→详情刷新→state=idle）后复位，
// 发送键随之恢复。服务端幂等（claude 对空闲进程 Interrupt 无害），收敛前
// 的重复点击即使漏过门也无害。
const stopping = ref(false)
const stopRequested = ref(false)

// stopGenerating 点停止键：POST interrupt 只打断当前生成（进程保留），
// 与会话详情的“停止会话”（杀进程）不同路。失败 toast 并复位乐观标记
// （指示恢复），停止键仍在，可重试。
async function stopGenerating(): Promise<void> {
  if (stopping.value || stopRequested.value) return
  stopping.value = true
  stopRequested.value = true
  try {
    await interruptSession(props.sessionID)
  } catch (err) {
    stopRequested.value = false
    showToast(err instanceof ApiError ? err.message : t('sessions.chatStopFailed'))
  } finally {
    stopping.value = false
  }
}

// running 任意方向变化都意味着状态已收敛：转 false（本条停止生效，轮次
// 信号把会话带回已完成）或重新转 true（新一轮开始）都让乐观标记让位给
// 真实状态。
watch(
  () => props.running,
  () => {
    stopRequested.value = false
  },
)
</script>

<template>
  <div class="session-chat" :class="{ 'session-chat--full': props.fullHeight }" data-testid="session-chat-tab">
    <!-- 消息区容器恒存在（ui 评审修复 1）：fullHeight 形态 flex:1 撑开剩余
         高度，loading/错误/空态分支都渲染在这里——输入区因此恒排在文档流
         底部（钉底），不再悬浮半空。页签形态容器只是普通包裹，视觉不变。 -->
    <div class="session-chat__body" data-testid="chat-body">
      <!-- 首拉失败：明确错误态 + 重试，替代会一直转圈的 loading -->
      <EmptyState
        v-if="loadFailed && !loaded"
        compact
        class="session-chat__error"
        :text="t('sessions.chatLoadFailed')"
        data-testid="chat-load-error"
      >
        <van-button class="session-chat__retry" size="small" round plain type="primary" data-testid="chat-retry" @click="retryLoad">
          {{ t('common.retry') }}
        </van-button>
      </EmptyState>

      <van-loading v-else-if="!loaded" class="session-chat__loading" />

      <EmptyState v-else-if="isEmpty" compact :text="t('sessions.chatEmpty')" data-testid="chat-empty" />

      <div v-else ref="streamRef" class="session-chat__stream" data-testid="chat-stream" @scroll.passive="onStreamScroll">
        <template v-for="item in timelineItems" :key="item.key">
          <!-- 已决策卡随流上滚（票 09）：会话内决策后的卡离开底部卡区，
               落到请求发生的时刻，后续消息排在它之后。 -->
          <ChatPermissionCard
            v-if="item.kind === 'card'"
            :card="item.card"
            :deny-on-timeout="denyOnTimeout"
          />

          <!-- 权限决策痕迹（票 09 场景 A）：用户离开期间已终态的权限请求，
               以 system 行插回消息流——回来才看得懂 claude 为什么停过。 -->
          <div v-else-if="item.kind === 'trace'" class="session-chat__trace" data-testid="chat-request-trace">
            {{ t(traceLabelKey(item.trace.status), { tool: item.trace.toolName }) }}
          </div>

          <!-- 回显副本（票 10）：matchedSeq 命中的顶替持久化行（带“已送达”
               徽标），未对账的（发送中/失败）排在最新处。 -->
          <div
            v-else-if="item.kind === 'echo'"
            class="session-chat__row session-chat__row--user"
            data-testid="chat-echo"
            :data-status="item.echo.status"
          >
            <div class="session-chat__bubble session-chat__bubble--echo">
              <span class="session-chat__echo-text">{{ item.echo.text }}</span>
              <span class="session-chat__echo-meta">
                <span class="session-chat__echo-status" data-testid="chat-echo-status">
                  {{
                    item.echo.status === 'failed' && item.echo.rejectCode !== undefined
                      ? t('sessions.chatEchoRejected', { reason: rejectReasonText(item.echo.rejectCode) })
                      : item.echo.status === 'sent' && item.echo.wasRunning
                        ? t('sessions.chatEcho_sentSteered')
                        : t(`sessions.chatEcho_${item.echo.status}`)
                  }}
                </span>
                <template v-if="item.echo.status === 'failed'">
                  <button type="button" class="session-chat__echo-action" data-testid="chat-echo-resend" @click="resendEcho(item.echo)">
                    {{ t('sessions.chatEchoResend') }}
                  </button>
                  <button
                    type="button"
                    class="session-chat__echo-action"
                    :aria-label="t('sessions.chatEchoDismiss')"
                    data-testid="chat-echo-dismiss"
                    @click="dismissEcho(item.echo)"
                  >
                    ×
                  </button>
                </template>
              </span>
            </div>
          </div>

          <!-- 持久化消息行：未知内容类型（含预留的 image）占位卡；工具调用/
               结果（票 11 前缀契约）渲染为弱化步骤行——结果默认折叠、点击
               展开才经 MarkdownBody（renderMarkdown 消毒）渲染原文；其余
               text 正文照旧渲染 markdown 气泡。 -->
          <template v-else>
            <div v-if="item.msg.content_type !== 'text'" class="session-chat__unsupported" data-testid="chat-unsupported">
              {{ t('sessions.chatUnsupported') }}
            </div>
            <div
              v-else-if="stepOf(item) !== null"
              class="session-chat__step"
              :class="{ 'session-chat__step--error': stepResultOf(item)?.isError === true }"
              :data-step-kind="stepOf(item)?.kind"
              data-testid="chat-tool-step"
            >
              <!-- 调用行：步骤点 + 短工具名 + 参数摘要（一行，超长省略）。 -->
              <div v-if="stepCallOf(item) !== null" class="session-chat__step-line">
                <span class="session-chat__step-mark" aria-hidden="true">·</span>
                <span class="session-chat__step-tool">{{ stepCallOf(item)?.toolName }}</span>
                <span class="session-chat__step-args">{{ stepCallOf(item)?.rest }}</span>
              </div>
              <!-- 结果行：✓/✗ 标记 + 一行摘要；整行可点，展开/收起。 -->
              <button
                v-else
                type="button"
                class="session-chat__step-line session-chat__step-toggle"
                :aria-expanded="isResultExpanded(item.msg.seq) ? 'true' : 'false'"
                :title="isResultExpanded(item.msg.seq) ? t('sessions.chatStepCollapse') : t('sessions.chatStepExpand')"
                data-testid="chat-tool-result-toggle"
                @click="toggleResult(item.msg.seq)"
              >
                <span class="session-chat__step-mark" aria-hidden="true">{{ stepResultOf(item)?.isError ? '✗' : '✓' }}</span>
                <span class="session-chat__step-text">{{ stepResultOf(item)?.rest }}</span>
                <span class="session-chat__step-hint">{{ isResultExpanded(item.msg.seq) ? t('sessions.chatStepCollapse') : t('sessions.chatStepExpand') }}</span>
              </button>
              <!-- 展开的原文：完整消息文本经 MarkdownBody（renderMarkdown
                   消毒通道），折叠态完全不渲染——XSS 面不变。 -->
              <MarkdownBody
                v-if="stepResultOf(item) !== null && isResultExpanded(item.msg.seq)"
                class="session-chat__step-body"
                :text="item.msg.text"
              />
            </div>
            <div
              v-else
              class="session-chat__row"
              :class="`session-chat__row--${isStoppedMarker(item.msg) ? 'system' : item.msg.role}`"
              data-testid="chat-message"
              :data-seq="item.msg.seq"
              :data-role="item.msg.role"
            >
              <!-- 本机窗口徽标（票 33）：origin=local_window 的消息是接管后
                   旧窗口写入、由代理补传的，徽标提示来源、防止误当成远程发
                   过去的内容；分叉警示由代理另插的 role=system 行承载（沿用
                   既有系统行样式）。 -->
              <span
                v-if="item.msg.origin === 'local_window'"
                class="session-chat__origin"
                data-testid="chat-origin-local"
              >
                {{ t('sessions.chatLocalWindow') }}
              </span>
              <!-- 旧数据的英文打断标记（票 39，spec 决策 47）：user 行正文
                   恰为 CLI 标记的历史行不再渲染成英文用户气泡，收敛成安静
                   的“已停止”系统提示。行版式按系统行走（居中，见行类绑定），
                   data-role 保留真实身份；全文精确匹配的取舍照实说：只有
                   用户亲手敲出与标记一字不差的原文才会撞上（重载后同样被
                   收敛），概率近乎为零，换来旧数据不再漏英文。 -->
              <span
                v-if="isStoppedMarker(item.msg)"
                class="session-chat__system"
                data-testid="chat-system"
              >{{ t('sessions.chatStoppedMarker') }}</span>
              <MarkdownBody
                v-else-if="item.msg.role !== 'system'"
                class="session-chat__bubble"
                :class="{ 'session-chat__bubble--assistant': item.msg.role === 'assistant' }"
                :text="item.msg.text"
              />
              <!-- “本轮结束”系统行（票 34，spec 决策 42）：收敛成一句话
                   “本轮结束 · 耗时”，原文（success/轮数/错误附言）进悬浮
                   title；带错误附言与格式不明的行不收敛（错误要完整可读），
                   走原 markdown 通道。票 39：用户主动停止的轮次收敛为
                   “本轮结束 · 已停止 · 耗时”。 -->
              <span
                v-else-if="turnEndCopy(item.msg.text) !== ''"
                class="session-chat__system session-chat__system--turnend"
                data-testid="chat-system"
                :title="item.msg.text"
              >{{ turnEndCopy(item.msg.text) }}</span>
              <MarkdownBody v-else class="session-chat__system" data-testid="chat-system" :text="item.msg.text" />
            </div>
          </template>
        </template>

        <!-- 权限审批卡（票 09）：pending 实时出现在消息流底部，位置固定
             （回显之后、流式气泡之前）；决策后转入时间线随流上滚。
             票 51：只读模式也照常渲染——hook 路径的权限请求由 Hermes 审批，
             Claude Code 的 PreToolUse 阻塞等这个答复；允许/拒绝/附言都保留。
             已决策痕迹仍在时间线里作为历史展示。 -->
        <ChatPermissionCard
          v-for="card in pendingPermCards"
          :key="card.id"
          :card="card"
          :deny-on-timeout="denyOnTimeout"
          @decide="(body) => decidePerm(card, body)"
        />

        <!-- 流式气泡（票 08）：agent.delta 累积的临时 assistant 气泡，半透明
             + 打字光标；agent.message 回拉完成后整体清空，终稿以持久化消息
             为准。放在持久化消息之后，符合“回答正在生成”的阅读顺序。 -->
        <div
          v-for="bubble in streaming"
          :key="bubble.key"
          class="session-chat__row session-chat__row--assistant"
          data-testid="chat-streaming"
          :data-stream-key="bubble.key"
        >
          <MarkdownBody class="session-chat__bubble session-chat__bubble--assistant session-chat__bubble--streaming" :text="bubble.text" />
        </div>
      </div>
    </div>

    <!-- 输入框随时可发：会话 running 时给“正在生成…”指示（不等第一个
         delta，票 10）与 steering（并入当前轮）标注；会话已结束则禁用并
         提示。composer 槽（票 15，spec 决策 21）：调用方可用同名插槽替换
         整个输入区。票 48 A：只读（本机记录）时缺省内容整体不渲染——没有
         插槽也不会有输入框/发送/停止；工作台用插槽放说明与接管入口。 -->
    <div class="session-chat__composer">
      <slot name="composer">
        <template v-if="!props.readOnly">
        <!-- 票 27：所在远程助手在本机暂停（急停）——说明原因并禁用发送；
             查看历史、拒绝、停止不受限（停止键仍在运行态显示）。 -->
        <span v-if="paused" class="session-chat__paused" data-testid="chat-paused">
          {{ t('sessions.chatPaused') }}
        </span>
        <span v-if="props.signing.blocked" class="session-chat__blocked" data-testid="chat-signing-blocked">
          {{ t(props.signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing') }}
        </span>
        <!-- ended 提示按来源分流（票 32 追加）：hooks 会话维持“会话已结束”
             + 禁用；远程会话的 ended 只是这一轮的句点——助手离线给“上线后
             自动继续”提示，在线时不插提示（发送即自然续开）。 -->
        <span v-if="ended && !props.remote" class="session-chat__ended" data-testid="chat-ended">
          {{ t('sessions.chatEnded') }}
        </span>
        <span v-else-if="ended && props.agentOffline" class="session-chat__ended" data-testid="chat-agent-offline">
          {{ t('sessions.chatAgentOffline') }}
        </span>
        <template v-else-if="running">
          <span v-if="!stopRequested" class="session-chat__generating" data-testid="chat-generating">
            <span class="session-chat__generating-dots" aria-hidden="true">●</span>
            {{ t('sessions.chatGenerating') }}
          </span>
          <span class="session-chat__steering" data-testid="chat-steering">
            {{ t('sessions.chatSteering') }}
          </span>
        </template>
        <div class="session-chat__compose-row">
          <van-field
            v-model="draft"
            class="session-chat__input"
            type="textarea"
            rows="1"
            autosize
            :disabled="composerDisabled"
            :placeholder="t('sessions.chatPlaceholder')"
            data-testid="chat-input"
          />
          <!-- 发送键（票 32 起）“生成中不再隐藏”：对话即队列——运行中
               发送照常走 POST /sessions/{id}/messages（服务端并入当前轮），
               与停止键并排、互不替代。键恒在（旧形态 hooks ended 下也只是
               禁用不隐藏），禁用条件收口在 composerDisabled：远程会话的
               ended 不再禁用（自动续开），hooks 的 ended 维持禁用。 -->
          <van-button
            round
            type="primary"
            size="small"
            :loading="sending"
            :disabled="sending || composerDisabled"
            data-testid="chat-send"
            @click="send"
          >
            {{ t('sessions.chatSend') }}
          </van-button>
          <!-- 停止键（票 21，spec 决策 33）：运行中方块停止图标，claude
               code 同款交互。点击只打断当前生成（interrupt，进程保留），
               与会话详情的“停止会话”（杀进程）不同路；发送照常（票 32）。
               在途（stopping）禁用防重复提交；失败 toast 后可重试。 -->
          <van-button
            v-if="running && !ended"
            round
            type="danger"
            size="small"
            class="session-chat__stop"
            :disabled="stopping"
            :aria-label="t('sessions.chatStop')"
            :title="t('sessions.chatStop')"
            data-testid="chat-stop"
            @click="stopGenerating"
          >
            <span class="session-chat__stop-icon" aria-hidden="true"></span>
          </van-button>
        </div>
        </template>
      </slot>
    </div>
  </div>
</template>

<style lang="scss" scoped src="./SessionChatPanel.scss"></style>
