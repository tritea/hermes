<script setup lang="ts">
// 会话详情的“对话”页签（remote-agent 票 04，spec 3.5/5）：仅远程会话
// 显示（页签显隐由 SessionDetailView 按 session.source 把关）。消息流按
// seq 升序渲染；REST 按 after=本地最大 seq 增量拉（循环翻到 has_more=
// false），agent.message 只是一条轻量信号（载荷只有 claude_session_id 与
// max_seq，不含正文）——正文一律回拉接口，服务端是消息的唯一权威，前端
// 不做本地插值。发送走 POST /sessions/{id}/messages：回合中发送由服务端
// 并入当前轮（steering），成功后只清空输入框，新消息等事件回流。
//
// 实时监听与 SessionDetailView 的时间线同一模式（watch realtime store 的
// lastSeq，按事件序号去重），不新增 store：消息是会话维度的分页状态，不
// 是收件箱那样的全局投影。流式增量（remote-agent 票 08，agent.delta）在
// 同一条监听里累积成临时气泡——不落库，agent.message 回拉完成后清空，
// 终稿以持久化消息为准。
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { listSessionMessages, sendSessionMessage } from '@/api/endpoints'
import type { AgentMessage, StreamEvent } from '@/api/schema'
import { StreamEventType } from '@/api/schema'
import EmptyState from '@/components/EmptyState.vue'
import MarkdownBody from '@/components/MarkdownBody.vue'
import { useRealtimeStore } from '@/stores/realtime'

// ended 由会话详情按 session.state 传入：已结束的会话不再接受输入（服务端
// 也不会再开新回合），面板据此禁用发送并给一行提示。fullHeight 是工作台
// 形态（remote-agent 票 08）：消息区吃掉容器剩余高度内部滚动、输入区贴底
// （页签里维持 60vh 的内嵌形态）。
const props = withDefaults(defineProps<{ sessionID: string; running: boolean; ended?: boolean; fullHeight?: boolean }>(), {
  ended: false,
  fullHeight: false,
})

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

// isEmpty 只在“拉完且确实没有消息、也没有进行中的流”时为真：首拉未完成
// 不闪空态；首条回答正在流式到达时空态让位给气泡。
const isEmpty = computed(() => loaded.value && sortedMessages.value.length === 0 && streaming.value.length === 0)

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

// 只对挂载之后新到的事件反应：挂载本身会从 after=0 全量拉平，历史事件
// 不需要再拉一次（SessionDetailView 的时间线同一初始化次序）。delta 走
// 专列计数，与 seq 主道互不相干。
let seenEventSeq = 0
let seenDeltaCount = 0

onMounted(() => {
  seenEventSeq = realtime.lastSeq
  seenDeltaCount = realtime.deltaCount
  enqueuePull()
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

// 终稿信号：agent.message 触发增量拉取并在成功后清气泡（终稿以持久化
// 消息为准）；其余序列事件与本面板无关。
watch(
  () => realtime.lastSeq,
  () => {
    const fresh = realtime.events.filter((ev) => typeof ev.seq === 'number' && ev.seq > seenEventSeq)
    seenEventSeq = realtime.lastSeq
    if (fresh.some(isAgentMessageForSession)) enqueuePull({ clearStreamingAfter: true })
  },
)

// 新消息渲染后（flush: 'post' 保证 DOM 已更新）在贴底时跟随到最底。
// 首拉完成与增量拉取都会经过这里；上翻历史的用户 stickToBottom=false，
// 不抢滚动位置。流式片段的高频到达走下面同一个门槛，不逐条观察。
watch(
  () => sortedMessages.value.length,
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

// send 发送当前输入：空串直接忽略；成功只清空输入框——回应无正文，新
// 消息经 agent.message 事件回流再增量拉取。
async function send(): Promise<void> {
  const text = draft.value.trim()
  if (text === '' || sending.value) return
  sending.value = true
  try {
    await sendSessionMessage(props.sessionID, text)
    draft.value = ''
    // 发送成功后如果仍在底部，保持视野在最新位置（真正的回应消息随后
    // 经事件回流，仍走上面的增量自动滚动）。
    if (stickToBottom.value) {
      await nextTick()
      scrollStreamToBottom()
    }
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('sessions.chatSendFailed'))
  } finally {
    sending.value = false
  }
}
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
        <template v-for="msg in sortedMessages" :key="msg.seq">
          <!-- 未知内容类型（含预留的 image）：占位卡，不渲染原文 -->
          <div v-if="msg.content_type !== 'text'" class="session-chat__unsupported" data-testid="chat-unsupported">
            {{ t('sessions.chatUnsupported') }}
          </div>
          <!-- text 正文渲染 markdown（MarkdownBody 内部经 renderMarkdown 消
               毒）：user 右对齐气泡、assistant 左对齐气泡、system 居中灰字
               不套气泡；其余未知角色按左对齐兜底。assistant 气泡带防塌缩
               修饰类（ui 评审修复 2：markdown 列表/短行不收成窄列）。 -->
          <div
            v-else
            class="session-chat__row"
            :class="`session-chat__row--${msg.role}`"
            data-testid="chat-message"
            :data-seq="msg.seq"
            :data-role="msg.role"
          >
            <MarkdownBody
              v-if="msg.role !== 'system'"
              class="session-chat__bubble"
              :class="{ 'session-chat__bubble--assistant': msg.role === 'assistant' }"
              :text="msg.text"
            />
            <MarkdownBody v-else class="session-chat__system" :text="msg.text" />
          </div>
        </template>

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

    <!-- 输入框随时可发：会话 running 时旁注 steering（并入当前轮）；
         会话已结束则禁用并提示。 -->
    <div class="session-chat__composer">
      <span v-if="ended" class="session-chat__ended" data-testid="chat-ended">
        {{ t('sessions.chatEnded') }}
      </span>
      <span v-else-if="running" class="session-chat__steering" data-testid="chat-steering">
        {{ t('sessions.chatSteering') }}
      </span>
      <div class="session-chat__compose-row">
        <van-field
          v-model="draft"
          class="session-chat__input"
          type="textarea"
          rows="1"
          autosize
          :disabled="ended"
          :placeholder="t('sessions.chatPlaceholder')"
          data-testid="chat-input"
        />
        <van-button
          round
          type="primary"
          size="small"
          :loading="sending"
          :disabled="sending || ended"
          data-testid="chat-send"
          @click="send"
        >
          {{ t('sessions.chatSend') }}
        </van-button>
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.session-chat {
  display: flex;
  flex-direction: column;
  gap: var(--sp-3);

  // 工作台全高形态（票 08）：根元素吃掉容器剩余高度，消息区容器 flex:1
  // 撑开（ui 评审修复 1：loading/错误/空态分支也在容器里，输入区恒钉底，
  // 含安全区），消息流内部滚动。空态/加载/错误在容器内垂直居中。页签里
  // 维持 60vh 的内嵌形态，不受影响。
  &--full {
    flex: 1;
    min-height: 0;
    height: 100%;

    .session-chat__body {
      flex: 1;
      display: flex;
      flex-direction: column;
      justify-content: center;
    }

    .session-chat__stream {
      flex: 1;
      min-height: 0;
      max-height: none;
    }
  }

  // 消息区容器（ui 评审修复 1）：恒存在的包裹层。页签形态不参与伸缩，
  // 分支元素按文档流排在输入区之前（与旧版一致）。
  &__body {
    min-height: 0;
  }

  &__loading {
    padding: var(--sp-6);
    text-align: center;
  }

  &__retry {
    margin-top: var(--sp-2);
  }

  // 消息流：纵向排列，行内按角色对齐；内部滚动承载自动跟随（上翻查看
  // 历史时不被新消息拉回）。overscroll-behavior 防止滚到边界时带动整页。
  &__stream {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    max-height: 60vh;
    overflow-y: auto;
    overscroll-behavior: contain;
    -webkit-overflow-scrolling: touch;
  }

  &__row {
    display: flex;
    min-width: 0;

    &--user {
      justify-content: flex-end;

      .session-chat__bubble {
        background: var(--accent);
        color: #fff;
      }
    }

    &--assistant {
      justify-content: flex-start;
    }

    // system：灰色居中小字，不套气泡。
    &--system {
      justify-content: center;
    }
  }

  &__bubble {
    // min-width: 0 + overflow-wrap：长 URL/长单词不把气泡撑破（flex 子项
    // 默认 min-width:auto 会被内容顶宽）。
    min-width: 0;
    max-width: 86%;
    padding: var(--sp-2) var(--sp-3);
    border-radius: var(--radius-md);
    background: var(--surface-2);
    color: var(--ink-1);
    font-size: var(--fs-13);
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  // assistant 气泡防塌缩（ui 评审修复 2）：markdown 有序列表/短行时
  // shrink-to-fit 会把气泡收成窄列——给一块地板（面板宽 30% 与 220px
  // 取小者）。底色用白（--surface）加描边与极软投影（与列表卡片同一
  // 形态）：旧 --surface-2 与面板底色（--bg）几乎不可辨，气泡边界看
  // 不出来。user 气泡保持 min-width: 0。
  &__bubble--assistant {
    min-width: min(220px, 30%);
    background: var(--surface);
    border: 1px solid var(--border);
    box-shadow: var(--shadow-xs);
  }

  &__system {
    min-width: 0;
    max-width: 92%;
    color: var(--ink-4);
    font-size: var(--fs-12);
    text-align: center;
    overflow-wrap: anywhere;
    word-break: break-word;
  }

  // 流式中的气泡（票 08）：半透明 + 打字光标；终稿替换后光标消失。
  &__bubble--streaming {
    opacity: 0.85;

    &::after {
      content: '▍';
      margin-left: 2px;
      color: var(--ink-3);
      animation: chat-cursor 1s steps(2, start) infinite;
    }
  }

  // 占位卡（未知内容类型）：虚线弱提示，与收件箱分区空态同一形态。
  &__unsupported {
    align-self: center;
    padding: var(--sp-2) var(--sp-3);
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    font-size: var(--fs-12);
    color: var(--ink-4);
  }

  &__composer {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    // 移动端安全区：输入区不贴着 iPhone 底部横条。
    padding-bottom: calc(var(--sp-1) + env(safe-area-inset-bottom, 0px));
  }

  &__steering,
  &__ended {
    align-self: flex-end;
    font-size: var(--fs-12);
    color: var(--ink-3);
  }

  &__compose-row {
    display: flex;
    align-items: flex-end;
    gap: var(--sp-2);
  }

  &__input {
    flex: 1;
    min-width: 0;
    border-radius: var(--radius-md);
    background: var(--surface-2);
    padding: var(--sp-1) var(--sp-2);
  }
}

// 打字光标闪烁；减弱动效偏好下退化为常显光标。
@keyframes chat-cursor {
  50% {
    opacity: 0;
  }
}

@media (prefers-reduced-motion: reduce) {
  .session-chat__bubble--streaming::after {
    animation: none;
  }
}
</style>
