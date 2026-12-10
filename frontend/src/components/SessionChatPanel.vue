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
// 是收件箱那样的全局投影。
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
// 也不会再开新回合），面板据此禁用发送并给一行提示。
const props = withDefaults(defineProps<{ sessionID: string; running: boolean; ended?: boolean }>(), {
  ended: false,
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

// isEmpty 只在“拉完且确实没有消息”时为真：首拉未完成不闪空态。
const isEmpty = computed(() => loaded.value && sortedMessages.value.length === 0)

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

// enqueuePull 排一次拉取。首拉失败必须进入可重试的错误态——否则 loaded
// 永远为 false，页面会一直转圈；增量失败则保留已渲染的消息（下一轮事件
// 再来时续拉），只做一次轻提示。
function enqueuePull(): void {
  pullChain = pullChain
    .then(pullOnce)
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
// 不需要再拉一次（SessionDetailView 的时间线同一初始化次序）。
let seenEventSeq = 0

onMounted(() => {
  seenEventSeq = realtime.lastSeq
  enqueuePull()
})

watch(
  () => realtime.lastSeq,
  () => {
    const fresh = realtime.events.filter((ev) => ev.seq > seenEventSeq)
    seenEventSeq = realtime.lastSeq
    if (fresh.some(isAgentMessageForSession)) enqueuePull()
  },
)

// 新消息渲染后（flush: 'post' 保证 DOM 已更新）在贴底时跟随到最底。
// 首拉完成与增量拉取都会经过这里；上翻历史的用户 stickToBottom=false，
// 不抢滚动位置。
watch(
  () => sortedMessages.value.length,
  () => {
    if (!stickToBottom.value) return
    scrollStreamToBottom()
  },
  { flush: 'post' },
)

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
  <div class="session-chat" data-testid="session-chat-tab">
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
             不套气泡；其余未知角色按左对齐兜底。 -->
        <div
          v-else
          class="session-chat__row"
          :class="`session-chat__row--${msg.role}`"
          data-testid="chat-message"
          :data-seq="msg.seq"
          :data-role="msg.role"
        >
          <MarkdownBody v-if="msg.role !== 'system'" class="session-chat__bubble" :text="msg.text" />
          <MarkdownBody v-else class="session-chat__system" :text="msg.text" />
        </div>
      </template>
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

  &__system {
    min-width: 0;
    max-width: 92%;
    color: var(--ink-4);
    font-size: var(--fs-12);
    text-align: center;
    overflow-wrap: anywhere;
    word-break: break-word;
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
</style>
