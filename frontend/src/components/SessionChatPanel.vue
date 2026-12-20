<script setup lang="ts">
// 会话的对话面板（remote-agent 票 04 起；票 55 换观感并把渲染拆分）。数据
// 与编排全在这里：消息按 after=本地最大 seq 增量拉（agent.message 只是轻
// 量信号），流式增量累积成临时气泡，发送走本地回显 + 服务端对账
// （chatEchoModel），审批卡由 useChatPermCards 编排。渲染拆给三个小组件：
// 时间线行 ChatTimelineRow（卡片/痕迹/回显/消息，票 56 起图片消息渲染成
// 图片气泡）、过程组 ChatToolStepsBlock（一轮的叙述与步骤收成一条默认
// 收起的紧凑条，票 62）、输入区 ChatComposer（圆角容器 + 图标发送/停止，
// 票 55）、全屏看图 ChatImageLightbox（票 56，打开状态在面板）。
//
// composer 槽（票 15，spec 决策 21）：输入端以具名插槽交给调用方替换。
// 票 48 A 起 hook 来源的对话只读（readOnly）：消息区照常，输入框/发送/
// 停止不出现；调用方在 composer 槽放说明与“在电脑上继续”。票 51：审批
// 保留。停止键语义（票 21/33）与 steering（票 32）不变。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { interruptSession, listSessionMessages, sendSessionMessage } from '@/api/endpoints'
import type { AgentMessage, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import ChatComposer from '@/components/ChatComposer.vue'
import ChatComposerNotes from '@/components/ChatComposerNotes.vue'
import ChatFollowStatus from '@/components/ChatFollowStatus.vue'
import ChatImageLightbox from '@/components/ChatImageLightbox.vue'
import ChatPermissionCard from '@/components/ChatPermissionCard.vue'
import ChatTimelineRow from '@/components/ChatTimelineRow.vue'
import ChatToolStepsBlock from '@/components/ChatToolStepsBlock.vue'
import MarkdownBody from '@/components/MarkdownBody.vue'
import { failPendingEcho, makeEcho, reconcileEchoes } from '@/components/chatEchoModel'
import type { ChatEcho } from '@/components/chatEchoModel'
import { followStatusOf } from '@/components/chatFollowStatus'
import { isInterjectionEcho } from '@/components/chatInterjectModel'
import type { InterjectionItem } from '@/components/chatInterjectModel'
import { rejectionOf, rejectionReasonKey } from '@/components/agentRejections'
import { buildTimelineItems } from '@/components/chatTimeline'
import { groupToolSteps } from '@/components/chatToolGroups'
import EmptyState from '@/components/EmptyState.vue'
import { useChatPermCards } from '@/components/useChatPermCards'
import { useRealtimeStore } from '@/stores/realtime'
import { modelForWire, sendPayload } from '@/security/commandPayload'
import { commandAuth } from '@/security/sessionSigning'
import { SIGN_ACTION_SEND } from '@/security/signing'
import type { ProxySigningState } from '@/security/sessionSigning'

// ended 由会话详情按 session.state 传入：hooks 会话据此禁用输入（远程会话
// 的 ended 是这一轮的句点，不禁）。fullHeight 是工作台形态（票 08）。
const props = withDefaults(
  defineProps<{
    sessionID: string
    running: boolean
    ended?: boolean
    fullHeight?: boolean
    // 票 24：所在助手的签名要求与本地配对状态（blocked 时禁用发送）。
    signing?: ProxySigningState
    // 票 24：会话工作目录——message.send 的签名载荷要绑 cwd。
    cwd?: string
    // 票 27：所在远程助手在本机暂停（急停）——禁用发送；停止不受限。
    paused?: boolean
    // 票 32 追加：会话来源是远程助手（source=agent）。
    remote?: boolean
    // 票 32 追加：所在远程助手当前离线（工作台按代理快照计算）。
    agentOffline?: boolean
    // 票 48 A：只读（hook 来源的本机记录）。
    readOnly?: boolean
    // 票 58：模型切换在途——禁用发送（行上的取值马上会变，旧值签名的
    // 消息会验签失败）。
    switching?: boolean
    // 票 58：会话行上的模型与推理强度（message.send 的签名与请求体据此，
    // 与服务器下发的帧保持一致）。
    model?: string
    effort?: string
    // 票 65：消息拉取、实时事件匹配、时间线行与取图用的会话 ID（缺省 =
    // sessionID；本机对话页看进展后指向跟随行；权限卡/发送/打断仍用本机行）。
    messagesSessionID?: string
    // 票 67：本机行上的插话气泡（含收件箱下的指令）；非空时按“正文与某条
    // 已送达插话全等、时间相差 2 分钟内”过滤重复的 user 行（Stop 的 block
    // 回应 reason 若进了记录文件，跟随通道会把它当消息再传一遍）。
    interjections?: InterjectionItem[]
    // 票 68：这条对话的成员行 ID 集合（审批卡与拒绝事件按集合匹配；
    // 缺省只认 sessionID）。
    permSessionIDs?: string[]
    // 工作台外部输入框的发送通道：面板创建回显、对账、异步拒绝与重发都
    // 走这里；缺省用面板默认输入区自己的 POST。
    externalSend?: (text: string) => Promise<boolean>
  }>(),
  {
    ended: false,
    fullHeight: false,
    cwd: '',
    paused: false,
    remote: false,
    agentOffline: false,
    readOnly: false,
    switching: false,
    model: '',
    effort: '',
    messagesSessionID: '',
    interjections: () => [],
    permSessionIDs: () => [],
    signing: () => ({ proxyFP: '', requireSigned: '', paired: false, blocked: false, needsHTTPS: false }),
  },
)

// permIDs 审批卡与拒绝事件匹配用的成员行集合：显式传入的成员行；缺省
// 回退页面行 ID。
const permIDs = computed<readonly string[]>(() => {
  const ids = props.permSessionIDs ?? []
  const clean = ids.filter((id) => id !== '')
  return clean.length > 0 ? clean : [props.sessionID]
})


// pendingChange 向父层上报本会话 pending 权限数量：工作台头部据此显示
// “等待审批”徽标（优先于 running）。决策后归零时同样上报。票 67：撤销
// 一条排队中的插话，接口编排在工作台。
const emit = defineEmits<{ pendingChange: [count: number]; revokeInterject: [id: string] }>()

// composerDisabled 输入与发送键的禁用条件（票 32 扩展）：会话“已结束”
// 只对本机 hooks 会话禁用——远程会话的 ended 只是这一轮的句点，服务端经
// message.send 自动续开原对话。签名被阻与助手暂停照旧禁用。
const composerDisabled = computed(
  () => (props.ended && !props.remote) || props.signing.blocked || props.paused || props.switching,
)

const { t } = useI18n({ useScope: 'global' })
const realtime = useRealtimeStore()

// messagesSessionID 消息区实际读写的会话 ID：票 65 起可由工作台指向跟随行
// （本机对话页看进展后），缺省仍是本面板的会话行 ID。
const messagesSessionID = computed(() =>
  props.messagesSessionID === undefined || props.messagesSessionID === '' ? props.sessionID : props.messagesSessionID,
)

// MESSAGE_PAGE_LIMIT 是契约的单页大小（spec 3.5：limit=100）。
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
// stickToBottom 由消息流的 scroll 事件维护：只有贴底时才自动滚动。
const stickToBottom = ref(true)

// sortedMessages 渲染顺序：seq 升序。复制后排序，不重排原数组。
const sortedMessages = computed(() => [...messages.value].sort((a, b) => a.seq - b.seq))

// timelineMessages 渲染用的消息：插话气泡存在时先滤掉回显重复的 user 行
// （票 67，isInterjectionEcho）；没有插话时零开销走原序。
const timelineMessages = computed(() => {
  const remarks = props.interjections ?? []
  return remarks.length === 0 ? sortedMessages.value : sortedMessages.value.filter((msg) => !isInterjectionEcho(msg, remarks))
})

// —— 跟随状态行（票 64，方案 E）——
// 对话里有本机窗口写入的消息时，对话区顶部一行“电脑上的窗口：N 前有更新”
// （GLOSSARY 的跟随）。相对时间每 FOLLOW_REFRESH_MS 走一格：nowTick 只是
// 刷新节拍，档位计算在 chatFollowStatus 纯函数（只读现有消息，契约 C5）。
const FOLLOW_REFRESH_MS = 30_000
const nowTick = ref(Date.now())
let followTimer: ReturnType<typeof setInterval> | null = null

const followStatus = computed(() => followStatusOf(sortedMessages.value, nowTick.value))

// —— 发送回显（remote-agent 票 10，spec 决策 14）——
const echoes = ref<ChatEcho[]>([])

// —— 流式气泡（remote-agent 票 08，agent.delta 契约）——

interface StreamingBubble {
  key: string
  text: string
}

const streaming = ref<StreamingBubble[]>([])

interface DeltaPiece {
  streamKey: string
  text: string
}

// deltaOf 宽松解析一条 agent.delta：键缺失/类型不对（含不属于本会话）
// 返回 null，事件整体忽略——坏载荷不触发渲染也不报错。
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
// 对象（不可变约定）。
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

// isEmpty 只在“拉完且确实没有内容（消息/回显/痕迹/卡/插话气泡）、也没有
// 进行中的流”时为真：首拉未完成不闪空态。
const hasTimelineContent = computed(
  () => sortedMessages.value.length > 0 || permTraces.value.length > 0 || echoes.value.length > 0 ||
    (props.interjections ?? []).length > 0,
)
const isEmpty = computed(
  () => loaded.value && !hasTimelineContent.value && permCards.value.length === 0 && streaming.value.length === 0,
)

// streamingVolume 流式内容的总量：贴底时跟随到最新片段。
const streamingVolume = computed(() => streaming.value.reduce((sum, bubble) => sum + bubble.text.length, 0))

// appendMessages 合并一页新消息：按 seq 去重，全部新数组。
function appendMessages(incoming: AgentMessage[]): void {
  const known = new Set(messages.value.map((m) => m.seq))
  const fresh = incoming.filter((m) => !known.has(m.seq))
  if (fresh.length === 0) return
  messages.value = [...messages.value, ...fresh]
  lastSeq.value = fresh.reduce((max, m) => Math.max(max, m.seq), lastSeq.value)
}

// reconcileEchoesNow 把已落库的消息对到回显副本上（票 10）。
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

function distanceToBottom(el: HTMLElement): number {
  return el.scrollHeight - el.scrollTop - el.clientHeight
}

function onStreamScroll(): void {
  const el = streamRef.value
  if (el === null) return
  stickToBottom.value = distanceToBottom(el) <= BOTTOM_THRESHOLD
}

// scrollStreamToBottom 平滑滚到底。jsdom 等环境可能没有 Element.scrollTo，
// 做存在性防御后退化成直接写 scrollTop。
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
// 排队执行保证每次 after=lastSeq 用的都是当时的最新值。
let pullChain: Promise<void> = Promise.resolve()

// pullOnce 从 after=lastSeq 拉到 has_more=false；成功才算加载完成。
// 票 65：途中消息区换到别的会话（看进展指向跟随行）就丢弃旧会话的回应。
async function pullOnce(): Promise<void> {
  const targetID = messagesSessionID.value
  for (;;) {
    const page = await listSessionMessages(targetID, lastSeq.value, MESSAGE_PAGE_LIMIT)
    if (messagesSessionID.value !== targetID) return
    const before = lastSeq.value
    appendMessages(page.messages)
    if (!page.has_more || lastSeq.value === before) break
  }
  reconcileEchoesNow()
  loaded.value = true
}

// enqueuePull 排一次拉取。opts.clearStreamingAfter：agent.message 触发的
// 拉取在成功后清空流式气泡（终稿已入库）。首拉失败必须进入可重试的
// 错误态；增量失败则保留已渲染的消息，只做一次轻提示。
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

// retryLoad 重新排队首拉：清掉错误态回到 loading，失败的页从当前 after 续上。
function retryLoad(): void {
  loadFailed.value = false
  enqueuePull()
}

// 票 65：消息源换到另一条会话（看进展成功、指向跟随行）时清空旧消息并从
// 新会话的 after=0 重拉；权限卡等仍按本机行，不随这里变。
watch(messagesSessionID, (next, prev) => {
  if (next === prev) return
  messages.value = []
  lastSeq.value = 0
  loaded.value = false
  loadFailed.value = false
  clearStreaming()
  enqueuePull()
})

// isAgentMessageForSession 只认本会话的 agent.message。
function isAgentMessageForSession(ev: StreamEvent): boolean {
  if (ev.type !== StreamEventType.AgentMessage) return false
  if (ev.payload === null || typeof ev.payload !== 'object') return false
  const payload = ev.payload as Record<string, unknown>
  return payload.claude_session_id === messagesSessionID.value
}

// —— 权限卡的装配（remote-agent 票 09）——
const {
  permCards,
  permTraces,
  denyOnTimeout,
  pendingPermCards,
  decidePerm,
  loadPermCards,
  loadPermTraces,
  loadDenyPolicy,
  onStreamEvent,
  watchPendingCount,
} = useChatPermCards({ sessionIDs: () => permIDs.value })

watchPendingCount((count) => emit('pendingChange', count))

// timelineItems 渲染序列：消息（seq 升序）+ 审批痕迹/已决策卡 + 回显副本
// + 插话气泡（票 67，按 created_at 落位）。
const timelineItems = computed(() =>
  buildTimelineItems(timelineMessages.value, echoes.value, permCards.value, permTraces.value, props.interjections ?? []),
)

// —— 过程组（票 55 折叠条 → 票 62 过程组，spec 决策 65/69）——
// 一轮之内的过程叙述与工具步骤收成一条默认收起的紧凑条，最后的回答留
// 在组外；分组在 chatToolGroups 纯函数，折叠状态在这里维护（key 是组
// 首条消息的 seq）。
const groupedTimeline = computed(() => groupToolSteps(timelineItems.value))

// —— 实时图片（票 56，ADR-0015）——
// agentOnline 给图片气泡/全屏看图做在线判定（agentOffline 取反；未知按
// 在线处理，取图自己用 409 收敛）。lightboxMessage 是全屏看图正在展示的
// 占位消息（null = 关闭）；lightboxPreviewUrl 是气泡已取到的预览垫底
// 图（原图取不到时仍能看）。原图只在组件存活期持有，关闭即释放。
const agentOnline = computed(() => props.agentOffline !== true)
const lightboxMessage = ref<AgentMessage | null>(null)
const lightboxPreviewUrl = ref<string | null>(null)

// expandedGroups 已展开的过程组（默认全收起）；expandedResults 组内
// 结果行的二级折叠（按 seq，票 11 语义随迁）。全程新 Set（不可变约定）。
const expandedGroups = ref<ReadonlySet<string>>(new Set())
const expandedResults = ref<Set<number>>(new Set())

function toggleGroup(key: string): void {
  const next = new Set(expandedGroups.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expandedGroups.value = next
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

// 只对挂载之后新到的事件反应：挂载本身会从 after=0 全量拉平。
let seenEventSeq = 0
let seenDeltaCount = 0

onMounted(() => {
  seenEventSeq = realtime.lastSeq
  seenDeltaCount = realtime.deltaCount
  enqueuePull()
  void loadPermCards()
  void loadPermTraces()
  void loadDenyPolicy()
  followTimer = setInterval(() => {
    nowTick.value = Date.now()
  }, FOLLOW_REFRESH_MS)
})

onBeforeUnmount(() => {
  emit('pendingChange', 0)
  if (followTimer !== null) {
    clearInterval(followTimer)
    followTimer = null
  }
})

// 流式增量（票 08）：delta 专列按计数差取尾部新条目，并进本会话的气泡。
watch(
  () => realtime.deltaCount,
  () => {
    const fresh = realtime.deltas.slice(realtime.deltas.length - (realtime.deltaCount - seenDeltaCount))
    seenDeltaCount = realtime.deltaCount
    for (const ev of fresh) {
      const delta = deltaOf(ev, messagesSessionID.value)
      if (delta !== null) applyDelta(delta.streamKey, delta.text)
    }
  },
)

// 序列事件：agent.message 触发增量拉取并在成功后清气泡；request.created/
// updated 驱动权限卡；message.rejected 让等待回执的回显转“未送达”（票 27）。
watch(
  () => realtime.lastSeq,
  () => {
    const fresh = realtime.events.filter((ev) => typeof ev.seq === 'number' && ev.seq > seenEventSeq)
    seenEventSeq = realtime.lastSeq
    if (fresh.some(isAgentMessageForSession)) enqueuePull({ clearStreamingAfter: true })
    for (const ev of fresh) {
      onStreamEvent(ev)
      // 票 27：远程助手拒绝 message.send——仍在等回执的回显转“未送达：
      // <原因>”（不会再有回放行到达，不能继续假装发送中）。页面首次加载
      // 追平的历史事件只补数据，不弹旧提示。
      if (ev.type === StreamEventType.AgentMessageRejected) {
        const rejection = rejectionOf(ev.payload)
        if (rejection !== null && permIDs.value.includes(rejection.sessionID)) {
          echoes.value = failPendingEcho(echoes.value, rejection.code)
          if (!realtime.isReplay(ev)) {
            showToast(t('sessions.chatEchoRejectedToast', { reason: t(rejectionReasonKey(rejection.code)) }))
          }
        }
      }
    }
  },
)

// 新内容渲染后在贴底时跟随到最底。上翻历史的用户不抢滚动位置。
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

// postMessage 发一条消息：签名载荷经 commandPayload（票 58）构造，绑定
// cwd 与会话行上的 model/effort；空取值不带键（与旧请求字节一致）。
async function postMessage(text: string): Promise<void> {
  // “默认”归一成空串：行上的值若是保留 id default（旧数据），请求体与
  // 签名载荷都不带 model。
  const outgoingModel = modelForWire(props.model)
  const auth = await commandAuth(
    props.signing,
    SIGN_ACTION_SEND,
    sendPayload({
      cwd: props.cwd,
      session_row_id: props.sessionID,
      text,
      model: outgoingModel,
      effort: props.effort,
    }),
  )
  if (outgoingModel !== '' || props.effort !== '') {
    await sendSessionMessage(props.sessionID, text, auth, outgoingModel, props.effort)
    return
  }
  if (auth === undefined) await sendSessionMessage(props.sessionID, text)
  else await sendSessionMessage(props.sessionID, text, auth)
}

// sendViaExternal 走外部发送通道（工作台 composer 槽）：成功返回 true；
// 失败已由工作台 toast，返回 false；未提供时回退面板自己的 postMessage。
async function sendViaExternal(text: string): Promise<boolean> {
  if (props.externalSend !== undefined) return props.externalSend(text)
  await postMessage(text)
  return true
}

// sendExternal 工作台外部输入框的发送入口（defineExpose）：先上屏回显副本，
// 再走 externalSend；HTTP 失败或发送被拒（返回 false）时副本转“发送失败”，
// 异步拒绝事件由面板的 message.rejected 分支转“未送达”。
async function sendExternal(rawText: string): Promise<boolean> {
  const text = rawText.trim()
  if (text === '' || sending.value || props.switching) return false
  sending.value = true
  const echo = makeEcho(nextEchoID(), text, lastSeq.value, props.ended, props.running)
  echoes.value = [...echoes.value, echo]
  let ok = false
  try {
    ok = await sendViaExternal(text)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('sessions.chatSendFailed'))
  }
  if (!ok) {
    echoes.value = echoes.value.map((it) => (it.id === echo.id && it.status === 'sending' ? { ...it, status: 'failed' as const } : it))
  }
  sending.value = false
  if (stickToBottom.value) {
    await nextTick()
    scrollStreamToBottom()
  }
  return ok
}

// resendEcho 重发一条失败的副本。
async function resendEcho(echo: ChatEcho): Promise<void> {
  if (echo.status !== 'failed' || sending.value || props.switching) return
  sending.value = true
  echoes.value = echoes.value.map((it) => (it.id === echo.id ? { ...it, status: 'sending' as const } : it))
  try {
    const ok = await sendViaExternal(echo.text)
    if (!ok) echoes.value = echoes.value.map((it) => (it.id === echo.id ? { ...it, status: 'failed' as const } : it))
  } catch (err) {
    echoes.value = echoes.value.map((it) => (it.id === echo.id ? { ...it, status: 'failed' as const } : it))
    showToast(err instanceof ApiError ? err.message : t('sessions.chatSendFailed'))
  } finally {
    sending.value = false
  }
}

// dismissEcho 撤下一条失败副本。
function dismissEcho(echo: ChatEcho): void {
  echoes.value = echoes.value.filter((it) => it.id !== echo.id)
}

// send 发送当前输入：空串直接忽略；先上屏回显副本（发送中），失败标
// “发送失败”允许就地重发；服务端回放到达后对账转“已送达”。
async function send(): Promise<void> {
  const text = draft.value.trim()
  if (text === '' || sending.value || props.switching) return
  sending.value = true
  const echo = makeEcho(nextEchoID(), text, lastSeq.value, props.ended, props.running)
  echoes.value = [...echoes.value, echo]
  draft.value = ''
  try {
    await postMessage(text)
  } catch (err) {
    echoes.value = echoes.value.map((it) => (it.id === echo.id ? { ...it, status: 'failed' as const } : it))
    showToast(err instanceof ApiError ? err.message : t('sessions.chatSendFailed'))
  } finally {
    sending.value = false
  }
  if (stickToBottom.value) {
    await nextTick()
    scrollStreamToBottom()
  }
}

// nextEchoID 生成本地回显副本的 ID：crypto.randomUUID 不可用时退化为
// 计数器（jsdom/旧内核）。
let echoCounter = 0
function nextEchoID(): string {
  echoCounter += 1
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `echo-${crypto.randomUUID()}`
  }
  return `echo-${echoCounter}-${Date.now()}`
}

// —— 停止生成（remote-agent 票 21，spec 决策 33）——

// stopping 是 interrupt 请求的在途门；stopRequested 是乐观收敛标记：点击
// 即置位——“正在生成”指示立刻消失，待 running prop 收敛后复位。
const stopping = ref(false)
const stopRequested = ref(false)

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

// running 任意方向变化都意味着状态已收敛：乐观标记让位给真实状态。
watch(
  () => props.running,
  () => {
    stopRequested.value = false
  },
)

defineExpose({ sendExternal })
</script>

<template>
  <div class="session-chat" :class="{ 'session-chat--full': props.fullHeight }" data-testid="session-chat-tab">
    <!-- 消息区容器恒存在（ui 评审修复 1）：fullHeight 形态 flex:1 撑开剩余
         高度，loading/错误/空态分支都渲染在这里——输入区恒钉底。 -->
    <div class="session-chat__body" data-testid="chat-body">
      <!-- 挂起横幅槽（票 67）：值守挂起的倒计时与“结束等待”。独立于下方
           各分支（错误/加载/空态/消息流都照常），恒在消息流之上。 -->
      <template v-if="$slots.banner">
        <slot name="banner" />
      </template>

      <!-- 首拉失败：明确错误态 + 重试，替代会一直转圈的 loading。 -->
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

      <div v-else-if="!loaded" class="session-chat__skeleton" data-testid="chat-loading" aria-hidden="true">
        <span v-for="i in 4" :key="i" class="session-chat__bone" :style="{ width: `${92 - (i % 2) * 28}%` }"></span>
      </div>

      <EmptyState v-else-if="isEmpty" compact :text="t('sessions.chatEmpty')" data-testid="chat-empty" />

      <!-- 跟随状态行（票 64）与消息流同属“已有内容”的分支：状态行钉在
           对话区顶部，消息流接在其后。 -->
      <template v-else>
        <ChatFollowStatus :status="followStatus" />

        <div ref="streamRef" class="session-chat__stream" data-testid="chat-stream" @scroll.passive="onStreamScroll">
          <!-- 限宽列（票 55）：消息流的最大宽度与放宽的行高都在这一层。 -->
          <div class="session-chat__col">
            <template v-for="entry in groupedTimeline" :key="entry.key">
              <!-- 过程组（票 62）：默认收起的紧凑条，点开看每句叙述与每一步。 -->
              <ChatToolStepsBlock
                v-if="entry.kind === 'group'"
                :group="entry"
                :expanded="expandedGroups.has(entry.key)"
                :expanded-results="expandedResults"
                @toggle="toggleGroup(entry.key)"
                @toggle-result="toggleResult"
              />

              <!-- 时间线行：审批卡 / 决策痕迹 / 发送回显 / 插话气泡 / 持久化消息。 -->
              <ChatTimelineRow
                v-else
                :item="entry"
                :deny-on-timeout="denyOnTimeout"
                :sessionID="messagesSessionID"
                :agentOnline="agentOnline"
                @resend="(entry) => resendEcho(entry.echo)"
                @dismiss="(entry) => dismissEcho(entry.echo)"
                @decide="(item, body) => decidePerm(item.card, body)"
                @expand-image="(message, previewUrl) => { lightboxMessage = message; lightboxPreviewUrl = previewUrl }"
                @revoke="(id) => emit('revokeInterject', id)"
              />
            </template>

            <!-- 权限审批卡（票 09）：pending 实时出现在消息流底部。票 51：
                 只读模式也照常渲染（hook 的 PreToolUse 在等网页的答复）。 -->
            <ChatPermissionCard
              v-for="card in pendingPermCards"
              :key="card.id"
              :card="card"
              :deny-on-timeout="denyOnTimeout"
              @decide="(body) => decidePerm(card, body)"
            />

            <!-- 流式气泡（票 08）：临时 assistant 气泡，半透明 + 打字光标；
                 终稿以持久化消息为准。 -->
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
      </template>

      <!-- 全屏看图（票 56，ADR-0015）：从图片气泡点开；进入时才取原图，
           关闭即释放（blob 只在组件存活期持有）。 -->
      <ChatImageLightbox
        v-if="lightboxMessage !== null"
        :sessionID="messagesSessionID"
        :message="lightboxMessage"
        :agentOnline="agentOnline"
        :previewUrl="lightboxPreviewUrl"
        @close="lightboxMessage = null; lightboxPreviewUrl = null"
      />
    </div>

    <!-- 输入区（票 55）：圆角容器 + 图标发送/停止。运行中给“正在生成”
         指示（不等第一个 delta）与 steering（并入当前轮）标注；只读时不
         渲染缺省输入端（工作台用插槽放说明与接管入口）。 -->
    <div class="session-chat__composer">
      <slot name="composer">
        <template v-if="!props.readOnly">
          <ChatComposerNotes
            :paused="paused"
            :signing="props.signing"
            :ended="ended"
            :remote="props.remote"
            :agent-offline="props.agentOffline"
            :running="running"
            :stop-requested="stopRequested"
          />
          <ChatComposer
            v-model="draft"
            :disabled="composerDisabled"
            :running="running"
            :ended="ended"
            :sending="sending"
            :stopping="stopping"
            @send="send"
            @stop="stopGenerating"
          />
        </template>
      </slot>
    </div>
  </div>
</template>


<style lang="scss" scoped src="./SessionChatPanel.scss"></style>
