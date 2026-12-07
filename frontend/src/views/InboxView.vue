<script setup lang="ts">
// 收件箱（system-design 第 7 节“/ 收件箱”）：待处理的请求 + 最近的提醒。
// 挂载时全量拉一次 pending 列表、提醒列表与 Token 列表（后者只为判断
// 是否从未建过 Token，用于空态引导）；后续由长轮询事件增量维护
//（realtime wiring → requests/notices store）。点开提醒即标记已读。
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { showToast, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { createInstruction, endNoticeHold } from '@/api/endpoints'
import type { DecisionBody } from '@/api/endpoints'
import RequestCard from '@/components/RequestCard.vue'
import EmptyState from '@/components/EmptyState.vue'
import ShortcutHelp from '@/components/ShortcutHelp.vue'
import { useKeyboardShortcuts } from '@/keyboard/shortcuts'
import { useRequestsStore } from '@/stores/requests'
import { useNoticesStore } from '@/stores/notices'
import type { NoticesEntry } from '@/stores/notices'
import { useTokensStore } from '@/stores/tokens'
import { isHoldActive } from '@/notices/hold'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const requests = useRequestsStore()
const notices = useNoticesStore()
const tokens = useTokensStore()
const { loaded: tokensLoaded } = storeToRefs(tokens)

const loadFailed = ref(false)
// hasTokenEver：账号是否至少建过一条 Token（吊销过的也算）；列表未
// 拉到时为 null，不显示引导也不报错。
const tokenCount = computed<number | null>(() => (tokensLoaded.value ? tokens.items.length : null))

onMounted(() => {
  refresh().catch(() => undefined)
  notices.load(true).catch(() => undefined)
  tokens.load(true).catch(() => undefined)
})

// 值守挂起中的 Stop 在“待处理”里给一个继续输入框（ADR-0009）：提醒在
// 挂起开始时创建，此期间收到的指令经总线立即送达并让 Claude 续做。
// “等待中”的判定与提醒详情共用 notices/hold.ts 的 isHoldActive。
const stopPending = computed(() =>
  notices.items.filter(
    (item) =>
      item.sessionId !== '' &&
      isHoldActive({ kind: item.kind, createdAt: item.createdAt, holdEndedAt: item.holdEndedAt }),
  ),
)
const stopReply = ref<Record<string, string>>({})
const stopSending = ref('')
const stopEnding = ref('')

// 挂起结束时服务端只改提醒行、不发事件：待处理卡片存在期间每 5 秒补拉
// 一次提醒列表，窗口一关卡片就移回“最近的提醒”。
let stopPollTimer: number | undefined
onMounted(() => {
  stopPollTimer = window.setInterval(() => {
    if (stopPending.value.length > 0) notices.load(true).catch(() => undefined)
  }, 5000)
})
onUnmounted(() => {
  if (stopPollTimer !== undefined) window.clearInterval(stopPollTimer)
})

// endStopHold 结束这次等待：服务端唤醒挂起、回空回应，Claude 停止本轮。
async function endStopHold(item: NoticesEntry): Promise<void> {
  if (stopEnding.value !== '') return
  stopEnding.value = item.id
  try {
    await endNoticeHold(item.id)
    showSuccessToast(t('inbox.stopPendingEnded'))
    notices.load(true).catch(() => undefined)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    stopEnding.value = ''
  }
}

async function sendStopReply(item: NoticesEntry): Promise<void> {
  const text = (stopReply.value[item.id] ?? '').trim()
  if (text === '' || stopSending.value !== '') return
  stopSending.value = item.id
  try {
    await createInstruction(item.sessionId, text, true, false)
    stopReply.value[item.id] = ''
    showSuccessToast(t('inbox.stopPendingSent'))
    // 指令到达后服务端会把提醒标成等待已结束；稍后补拉一次列表。
    window.setTimeout(() => {
      notices.load(true).catch(() => undefined)
    }, 600)
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    stopSending.value = ''
  }
}

// —— 值守中的 Token 提示条（ADR-0007）：只列有效且开着值守的 Token ——
const watchTokens = computed(() => tokens.watchTokens)
const watchNames = computed(() => watchTokens.value.map((it) => it.name).join(t('inbox.watchNamesSeparator')))
const watchBusy = ref(false)

async function disableAllWatch(): Promise<void> {
  if (watchBusy.value) return
  watchBusy.value = true
  try {
    await tokens.disableAllWatch()
    showSuccessToast(t('inbox.watchDisabledAll'))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('inbox.watchDisableFailed'))
  } finally {
    watchBusy.value = false
  }
}

async function refresh(): Promise<void> {
  loadFailed.value = false
  try {
    await Promise.all([requests.refreshPending(), notices.load(true)])
  } catch (err) {
    loadFailed.value = true
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

const pendingItems = computed(() => requests.items)
const noticeItems = computed(() => notices.items)

// —— 桌面快捷键（票 P2-04）：J/K 选中、D 拒绝、H 交回本地 ——
// 选中项默认是第一条；列表变化时夹住下标。
const selectedIndex = ref(-1)
const selectedItem = computed(() => pendingItems.value[selectedIndex.value] ?? null)

watch(
  pendingItems,
  (items) => {
    if (items.length === 0) {
      selectedIndex.value = -1
      return
    }
    if (selectedIndex.value < 0) {
      selectedIndex.value = 0
    } else if (selectedIndex.value >= items.length) {
      selectedIndex.value = items.length - 1
    }
  },
  { immediate: true },
)

function moveSelection(delta: number): void {
  if (pendingItems.value.length === 0) return
  if (selectedIndex.value < 0) {
    selectedIndex.value = 0
    return
  }
  const next = selectedIndex.value + delta
  selectedIndex.value = Math.min(Math.max(next, 0), pendingItems.value.length - 1)
}

// decideSelected 对选中请求一键拒绝或交回本地；同意刻意没有单键。
async function decideSelected(type: 'deny' | 'handback'): Promise<void> {
  const item = selectedItem.value
  if (item === null) return
  const body: DecisionBody = type === 'deny' ? { type: 'deny' } : { type: 'handback' }
  try {
    const outcome = await requests.decide(item.id, body)
    showToast(outcome === 'conflict' ? t('request.notPending') : t('request.submitted'))
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('request.submitFailed'))
  }
}

useKeyboardShortcuts({
  next: () => moveSelection(1),
  previous: () => moveSelection(-1),
  deny: () => void decideSelected('deny'),
  handback: () => void decideSelected('handback'),
})
const unreadCount = computed(() => noticeItems.value.filter((n) => n.readAt === null).length)
// showOnboarding：空收件箱 + 从未建过 Token（列表拉取成功且为空）。
const showOnboarding = computed(() => pendingItems.value.length === 0 && !loadFailed.value && tokenCount.value === 0)

function noticeTitle(title: string): string {
  return title !== '' ? title : t('inbox.notices')
}

// 提醒卡片的文案与图标按 kind 分派（票 P2-02）：turn_failed 红色、
// permission_prompt_seen 琥珀色；turn_finished 与未知 kind 保持现状
// （标题来自服务端，正文原样展示）。
interface NoticeKindView {
  icon: string
  tone: 'failed' | 'prompt' | 'plain'
  title: string
  body: string
}

function noticeViewOf(item: { kind: string; title: string; body: string }): NoticeKindView {
  if (item.kind === 'turn_failed') {
    return {
      icon: 'close',
      tone: 'failed',
      title: t('inbox.noticeTurnFailedTitle'),
      body: item.body !== '' ? item.body : t('inbox.noticeTurnFailedBody'),
    }
  }
  if (item.kind === 'permission_prompt_seen') {
    return {
      icon: 'bell',
      tone: 'prompt',
      title: t('inbox.noticePermissionTitle'),
      body: t('inbox.noticePermissionBody'),
    }
  }
  return { icon: '', tone: 'plain', title: noticeTitle(item.title), body: item.body }
}

// readNotice 打开（点击）一条提醒：未读的标一次已读，并跳到提醒详情
// （票 01）。已读的再点只跳转，不重复标。
function readNotice(item: NoticesEntry): void {
  if (item.readAt === null) notices.markRead(item.id).catch(() => undefined)
  router.push(`/notices/${item.id}`)
}
</script>

<template>
  <div class="inbox-page">
    <header class="inbox-hero">
      <div class="inbox-hero__row">
        <h1 class="inbox-hero__title">{{ t('inbox.title') }}</h1>
        <ShortcutHelp class="inbox-hero__help" />
        <button type="button" class="inbox-hero__refresh" :disabled="requests.loading" data-testid="inbox-refresh" :aria-label="t('common.refresh')" @click="refresh">
          <van-icon name="replay" :class="{ 'inbox-hero__spin': requests.loading }" />
        </button>
      </div>
      <p v-if="pendingItems.length > 0" class="inbox-hero__sub tabular" data-testid="inbox-count">
        <span class="inbox-hero__badge">{{ pendingItems.length }}</span>
        {{ t('inbox.pendingCount', { count: pendingItems.length }) }}
      </p>
    </header>

    <div v-if="watchTokens.length > 0" class="inbox-page__section">
      <div class="inbox-watch card" data-testid="inbox-watch-banner">
        <van-icon name="warning-o" class="inbox-watch__icon" />
        <span class="inbox-watch__text" data-testid="inbox-watch-names">{{ t('inbox.watchBanner', { names: watchNames }) }}</span>
        <van-button
          size="small"
          plain
          round
          :loading="watchBusy"
          data-testid="inbox-watch-disable-all"
          @click="disableAllWatch"
        >
          {{ t('inbox.watchDisableAll') }}
        </van-button>
      </div>
    </div>

    <div class="inbox-page__section">
      <h2 class="section-title">{{ t('inbox.pending') }}</h2>

      <div v-if="requests.loading && !requests.loadedOnce" class="inbox-page__skeleton">
        <div v-for="i in 3" :key="i" class="inbox-page__sk card">
          <van-skeleton title :row="2" :loading="true" />
        </div>
      </div>
      <van-empty v-else-if="loadFailed" image="error" :description="t('common.loadFailed')">
        <van-button size="small" plain type="primary" @click="refresh">{{ t('common.retry') }}</van-button>
      </van-empty>
      <div v-else-if="pendingItems.length === 0 && stopPending.length === 0" data-testid="inbox-empty">
        <EmptyState :text="t('inbox.empty')" />
      </div>
      <div v-else class="inbox-page__list" data-testid="inbox-list">
        <RequestCard
          v-for="item in pendingItems"
          :key="item.id"
          :item="item"
          :selected="item.id === selectedItem?.id"
        />
        <div v-for="item in stopPending" :key="item.id" class="stop-pending card" data-testid="stop-pending">
          <div class="stop-pending__head">
            <span class="stop-pending__title">{{ t('inbox.stopPendingTitle') }}</span>
            <span class="stop-pending__project">{{ item.title }}</span>
          </div>
          <p v-if="item.body !== ''" class="stop-pending__body">{{ item.body }}</p>
          <van-field
            v-model="stopReply[item.id]"
            type="textarea"
            rows="2"
            autosize
            :placeholder="t('inbox.stopPendingPlaceholder')"
            data-testid="stop-pending-input"
          />
          <div class="stop-pending__actions">
            <van-button
              round
              block
              type="primary"
              size="small"
              :loading="stopSending === item.id"
              :disabled="(stopReply[item.id] ?? '').trim() === ''"
              data-testid="stop-pending-send"
              @click="sendStopReply(item)"
            >
              {{ t('inbox.stopPendingSend') }}
            </van-button>
            <van-button
              round
              block
              plain
              size="small"
              :loading="stopEnding === item.id"
              data-testid="stop-pending-end"
              @click="endStopHold(item)"
            >
              {{ t('inbox.stopPendingEnd') }}
            </van-button>
          </div>
          <p class="stop-pending__hint">{{ t('inbox.stopPendingHint') }}</p>
        </div>
      </div>

      <!-- 从未建过 Token 的空态引导：创建 Token → 接入 Claude Code -->
      <div v-if="showOnboarding" class="inbox-onboard card" data-testid="inbox-onboarding">
        <div class="inbox-onboard__title">{{ t('inbox.onboardTitle') }}</div>
        <p class="inbox-onboard__body">{{ t('inbox.onboardBody') }}</p>
        <router-link to="/tokens/new" class="inbox-onboard__cta-link">
          <van-button round block type="primary" size="small" data-testid="inbox-onboard-cta">
            {{ t('inbox.onboardCta') }}
          </van-button>
        </router-link>
        <p class="inbox-onboard__hint">{{ t('inbox.onboardHint') }}</p>
      </div>
    </div>

    <div class="inbox-page__section">
      <h2 class="section-title">
        {{ t('inbox.notices') }}
        <span v-if="unreadCount > 0" class="inbox-page__unread tabular">{{ unreadCount }}</span>
      </h2>
      <div v-if="noticeItems.length === 0" class="inbox-page__quiet" data-testid="inbox-notices-empty">
        {{ t('inbox.noticesEmpty') }}
      </div>
      <div v-else class="inbox-page__notices card" data-testid="inbox-notices">
        <button
          v-for="item in noticeItems"
          :key="item.id"
          type="button"
          class="inbox-notice"
          :class="{ 'inbox-notice--unread': item.readAt === null }"
          data-testid="inbox-notice"
          @click="readNotice(item)"
        >
          <span v-if="noticeViewOf(item).icon !== ''" class="inbox-notice__icon" :class="`inbox-notice__icon--${noticeViewOf(item).tone}`">
            <van-icon :name="noticeViewOf(item).icon" />
          </span>
          <span v-else class="inbox-notice__dot" />
          <span class="inbox-notice__main">
            <span class="inbox-notice__title" :class="{ 'inbox-notice__title--failed': noticeViewOf(item).tone === 'failed' }">{{ noticeViewOf(item).title }}</span>
            <span v-if="item.holdEndedAt" class="inbox-notice__tag" data-testid="inbox-notice-hold-ended">
              {{ t('inbox.holdEnded') }}
            </span>
            <span v-if="noticeViewOf(item).body !== ''" class="inbox-notice__body">{{ noticeViewOf(item).body }}</span>
          </span>
          <van-icon name="arrow" class="inbox-notice__chev" />
        </button>
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.inbox-page {
  padding-bottom: calc(60px + var(--sp-4));

  &__section {
    padding: var(--sp-2) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
  }

  &__skeleton {
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }

  &__sk {
    padding: var(--sp-3) var(--sp-4);
  }

  &__unread {
    display: inline-block;
    min-width: 18px;
    text-align: center;
    margin-left: 6px;
    padding: 0 5px;
    border-radius: 9px;
    background: var(--accent-tint);
    color: var(--accent-strong);
    font-size: var(--fs-11);
    font-weight: 600;
    line-height: 18px;
    vertical-align: 1px;
  }

  &__quiet {
    padding: var(--sp-4);
    font-size: var(--fs-13);
    color: var(--ink-4);
    background: transparent;
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    text-align: center;
  }

  &__notices {
    overflow: hidden;
  }
}

.stop-pending {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  margin-bottom: var(--sp-3);
  padding: var(--sp-4);

  &__head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-2);
  }

  &__title {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
  }

  &__project {
    min-width: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__body {
    margin: 0;
    font-size: var(--fs-13);
    color: var(--ink-3);
    white-space: pre-wrap;
    word-break: break-word;
  }

  &__actions {
    display: flex;
    gap: var(--sp-2);

    > * {
      flex: 1;
    }
  }

  &__hint {
    margin: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
  }
}

.inbox-hero {
  padding: var(--sp-4) var(--sp-4) var(--sp-2);
  max-width: var(--col-max);
  margin: 0 auto;
  width: 100%;

  &__row {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }

  &__help {
    margin-left: auto;
  }

  &__title {
    flex: 1;
    font-size: var(--fs-24);
    font-weight: 700;
    letter-spacing: 0.01em;
    color: var(--ink-1);
    margin: 0;

    @media (min-width: 1024px) {
      font-size: 28px;
    }
  }

  &__refresh {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 34px;
    height: 34px;
    border: 1px solid var(--border);
    border-radius: 50%;
    background: var(--surface);
    color: var(--ink-2);
    font-size: 15px;
    cursor: pointer;
    transition: color var(--dur) var(--ease), border-color var(--dur) var(--ease), transform var(--dur) var(--ease);

    &:active {
      transform: scale(0.94);
      color: var(--accent);
      border-color: var(--accent-tint-strong);
    }

    &:disabled {
      opacity: 0.6;
    }
  }

  &__spin {
    animation: inbox-spin 0.9s linear infinite;
  }

  &__sub {
    display: flex;
    align-items: center;
    gap: 6px;
    margin: 4px 0 0;
    font-size: var(--fs-13);
    color: var(--ink-3);
    font-variant-numeric: tabular-nums;
  }

  &__badge {
    display: inline-block;
    min-width: 20px;
    text-align: center;
    padding: 0 6px;
    border-radius: 10px;
    background: var(--accent);
    color: #fff;
    font-size: var(--fs-12);
    font-weight: 600;
    line-height: 20px;
  }
}

@keyframes inbox-spin {
  from {
    transform: rotate(0deg);
  }

  to {
    transform: rotate(360deg);
  }
}

.inbox-watch {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: 10px var(--sp-4);
  border-color: var(--accent-tint-strong);
  background: var(--accent-tint);

  &__icon {
    flex-shrink: 0;
    color: var(--accent-strong);
    font-size: 16px;
  }

  &__text {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-13);
    font-weight: 500;
    color: var(--accent-strong);
    line-height: 1.45;
    word-break: break-word;
  }

  :deep(.van-button) {
    flex-shrink: 0;
  }
}

.inbox-onboard {
  margin-top: var(--sp-4);
  padding: var(--sp-4);
  border-style: dashed;
  box-shadow: none;

  &__title {
    font-size: var(--fs-15);
    font-weight: 600;
    color: var(--ink-1);
  }

  &__body {
    font-size: var(--fs-13);
    line-height: 1.6;
    color: var(--ink-2);
    margin: 6px 0 var(--sp-4);
  }

  &__cta-link {
    display: block;
    text-decoration: none;
  }

  &__hint {
    margin: var(--sp-2) 0 0;
    text-align: center;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }
}

.inbox-notice {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-2);
  width: 100%;
  padding: 11px var(--sp-4);
  border: none;
  border-bottom: 1px solid var(--border);
  background: var(--surface);
  text-align: left;
  cursor: pointer;
  transition: background var(--dur) var(--ease);

  &:last-child {
    border-bottom: none;
  }

  &:active {
    background: var(--surface-2);
  }

  &__dot {
    flex-shrink: 0;
    width: 6px;
    height: 6px;
    margin-top: 7px;
    border-radius: 50%;
    background: var(--border-strong);
  }

  &--unread &__dot {
    background: var(--accent);
  }

  // kind 图标（票 P2-02）：异常结束红色、本机确认琥珀色。
  &__icon {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    margin-top: 1px;
    border-radius: 50%;
    font-size: 13px;

    .van-icon {
      line-height: 1;
    }

    &--failed {
      background: var(--danger-tint, rgba(220, 38, 38, 0.12));
      color: var(--danger, #dc2626);
    }

    &--prompt {
      background: var(--warning-tint);
      color: var(--warning);
    }
  }

  &__main {
    flex: 1;
    min-width: 0;
  }

  &__title {
    display: block;
    font-size: var(--fs-14);
    font-weight: 500;
    color: var(--ink-1);
    line-height: 1.45;
  }

  &--unread &__title {
    font-weight: 600;
  }

  &__title--failed {
    color: var(--danger, #dc2626);
  }

  &__tag {
    display: inline-block;
    margin-top: 3px;
    padding: 0 6px;
    border-radius: 4px;
    background: var(--surface-2);
    color: var(--ink-4);
    font-size: var(--fs-11);
    line-height: 18px;
  }

  &__body {
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin-top: 2px;
    line-height: 1.5;
  }

  &__chev {
    flex-shrink: 0;
    color: var(--ink-4);
    font-size: 14px;
    margin-top: 3px;
  }
}
</style>
