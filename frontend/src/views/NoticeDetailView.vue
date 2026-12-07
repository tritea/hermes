<script setup lang="ts">
// 提醒详情（票 01）：按类型分派的标题与图标、会话行、时间、“等待中 /
// 等待已结束”标签与正文全文；值守等待中的 turn_finished 给出与收件箱
// 卡片相同的“发送并继续 / 结束等待”。打开时未读才标已读；等待期间每
// 5 秒补拉一次（票 08 落地后改事件驱动），窗口结束或离开页面即停。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { createInstruction, endNoticeHold, getClaudeSession, getNotice, markNoticeRead } from '@/api/endpoints'
import type { NoticeItem, SessionDetail } from '@/api/schema'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'
import { useNoticesStore } from '@/stores/notices'
import { isHoldActive } from '@/notices/hold'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
const notices = useNoticesStore()

const noticeID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
const notice = ref<NoticeItem | null>(null)
const session = ref<SessionDetail | null>(null)
const missing = ref(false)
const loadFailed = ref(false)
const reply = ref('')
const acting = ref(false)
// markedRead 防重复：打开未读提醒只标一次已读，轮询重拉不再触发。
const markedRead = ref(false)
let pollTimer: number | undefined

// holdActive 与收件箱待处理卡片同一判定（notices/hold.ts）。
const holdActive = computed(() => {
  const row = notice.value
  if (row === null) return false
  return isHoldActive({ kind: row.kind, createdAt: row.created_at, holdEndedAt: row.hold_ended_at ?? null })
})

// noticeViewOf 与收件箱卡片同一套类型映射：turn_failed 红、
// permission_prompt_seen 琥珀、其余用 title 原样。
const view = computed(() => {
  const row = notice.value
  if (row === null) return null
  if (row.kind === 'turn_failed') {
    return { icon: 'close', tone: 'failed' as const, title: t('inbox.noticeTurnFailedTitle') }
  }
  if (row.kind === 'permission_prompt_seen') {
    return { icon: 'bell', tone: 'prompt' as const, title: t('inbox.noticePermissionTitle') }
  }
  return { icon: '', tone: 'plain' as const, title: row.title !== '' ? row.title : t('inbox.notices') }
})

onMounted(() => {
  load().catch(() => undefined)
})

onBeforeUnmount(stopPolling)

async function load(): Promise<void> {
  if (noticeID.value === '') return
  try {
    const row = await getNotice(noticeID.value)
    missing.value = false
    loadFailed.value = false
    notice.value = row
    markReadOnce(row)
    await loadSession(row.session_id)
    if (holdActive.value) startPolling()
    else stopPolling()
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) {
      missing.value = true
      return
    }
    loadFailed.value = true
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

// runQuietly 后台执行、失败不上抛：标已读只是阅读的副产物，不能因为它
// 挂掉而打断 load() 后续的会话行加载。用 await 兜住返回值形态——直接链
// .catch 会在调用方不返回 Promise 时（测试桩、未来改签名）同步抛
// TypeError，正好把 load() 的 try 块炸掉。
async function runQuietly(call: unknown): Promise<void> {
  try {
    await call
  } catch {
    // store.markRead 失败时自己回滚；接口直调失败留待下次打开重标。
  }
}

// markReadOnce 打开未读提醒标一次已读：条目在收件箱 store 里走 store
// （界面立即反馈），不在（推送深链直进）就直接调接口；失败不影响阅读。
function markReadOnce(row: NoticeItem): void {
  if (row.read_at !== null || markedRead.value) return
  markedRead.value = true
  if (notices.items.some((it) => it.id === row.id)) {
    void runQuietly(notices.markRead(row.id))
    return
  }
  void runQuietly(markNoticeRead(row.id))
}

async function loadSession(sessionID: string): Promise<void> {
  if (sessionID === '') return
  try {
    session.value = await getClaudeSession(sessionID)
  } catch {
    session.value = null // 会话行已被到期清理：会话行整块隐藏
  }
}

// 轮询只在等待窗口内跑：窗口结束（hold_ended_at 落值）或离开页面即停。
function startPolling(): void {
  if (pollTimer !== undefined) return
  pollTimer = window.setInterval(() => {
    if (!holdActive.value) {
      stopPolling()
      return
    }
    getNotice(noticeID.value)
      .then((row) => {
        notice.value = row
        if (!holdActive.value) stopPolling()
      })
      .catch(() => undefined)
  }, 5000)
}

function stopPolling(): void {
  if (pollTimer !== undefined) {
    window.clearInterval(pollTimer)
    pollTimer = undefined
  }
}

// sendReply 发送并继续：给该会话下一条“下一轮结束”指令，挂起中的 Stop
// 经总线立即送达（ADR-0008/0011）。
async function sendReply(): Promise<void> {
  const row = notice.value
  const text = reply.value.trim()
  if (row === null || text === '' || acting.value) return
  acting.value = true
  try {
    await createInstruction(row.session_id, text, true, false)
    reply.value = ''
    showSuccessToast(t('inbox.stopPendingSent'))
    await load()
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    acting.value = false
  }
}

// endWait 结束这次值守等待：挂起中的 Stop 立即回空回应（ADR-0011）。
async function endWait(): Promise<void> {
  const row = notice.value
  if (row === null || acting.value) return
  acting.value = true
  try {
    await endNoticeHold(row.id)
    showSuccessToast(t('inbox.stopPendingEnded'))
    await load()
  } catch (err) {
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  } finally {
    acting.value = false
  }
}

function openSession(): void {
  const row = notice.value
  if (row !== null && row.session_id !== '') router.push(`/sessions/${row.session_id}`)
}
</script>

<template>
  <div class="notice-detail">
    <AppHeader :title="t('notices.detailTitle')" back @back="router.push('/')" />

    <van-empty v-if="missing" data-testid="notice-missing" :description="t('notices.missing')" />
    <van-loading v-else-if="notice === null && !loadFailed" class="notice-detail__loading" vertical />
    <van-empty v-else-if="notice === null" :description="t('common.loadFailed')">
      <van-button size="small" plain type="primary" @click="load">{{ t('common.retry') }}</van-button>
    </van-empty>

    <template v-else>
      <div class="notice-detail__body">
        <div class="notice-detail__head">
          <span v-if="view?.icon !== ''" class="notice-detail__icon" :class="`notice-detail__icon--${view?.tone}`">
            <van-icon :name="view?.icon" />
          </span>
          <span class="notice-detail__title">{{ view?.title }}</span>
          <van-tag v-if="holdActive" type="primary">{{ t('notices.holdActive') }}</van-tag>
          <van-tag v-else-if="notice.hold_ended_at !== null" data-testid="notice-hold-ended" type="default">
            {{ t('inbox.holdEnded') }}
          </van-tag>
        </div>

        <div class="notice-detail__meta">
          <span data-testid="notice-created">{{ formatDate(notice.created_at) }}</span>
        </div>

        <button
          v-if="session !== null"
          type="button"
          class="notice-detail__session card card--hover"
          data-testid="notice-session"
          @click="openSession"
        >
          <span class="notice-detail__session-main">
            <span class="notice-detail__session-name">{{ session.project_name }}</span>
            <span class="notice-detail__session-cwd">{{ session.cwd }}</span>
          </span>
          <van-icon name="arrow" />
        </button>

        <p v-if="notice.body !== ''" class="notice-detail__body-text">{{ notice.body }}</p>

        <div v-if="holdActive" class="notice-detail__actions card" data-testid="notice-hold-actions">
          <van-field
            v-model="reply"
            type="textarea"
            rows="2"
            autosize
            :placeholder="t('inbox.stopPendingPlaceholder')"
            data-testid="notice-hold-input"
          />
          <div class="notice-detail__buttons">
            <van-button
              round
              block
              type="primary"
              size="small"
              :loading="acting"
              :disabled="reply.trim() === ''"
              data-testid="notice-hold-send"
              @click="sendReply"
            >
              {{ t('inbox.stopPendingSend') }}
            </van-button>
            <van-button
              round
              block
              plain
              size="small"
              :disabled="acting"
              data-testid="notice-hold-end"
              @click="endWait"
            >
              {{ t('inbox.stopPendingEnd') }}
            </van-button>
          </div>
        </div>
      </div>
    </template>
  </div>
</template>

<style lang="scss" scoped>
.notice-detail {
  padding-bottom: calc(60px + var(--sp-4));

  &__loading {
    padding: var(--sp-6);
  }

  &__body {
    padding: var(--sp-2) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;
    display: flex;
    flex-direction: column;
    gap: var(--sp-3);
  }

  &__head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }

  &__title {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-16);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__icon {
    display: inline-flex;

    &--failed {
      color: var(--danger, #dc2626);
    }

    &--prompt {
      color: var(--warning);
    }
  }

  &__meta {
    font-size: var(--fs-12);
    color: var(--ink-4);
  }

  &__session {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    padding: var(--sp-3) var(--sp-4);
    text-align: left;
  }

  &__session-main {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }

  &__session-name {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
  }

  &__session-cwd {
    font-size: var(--fs-11);
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__body-text {
    margin: 0;
    padding: var(--sp-3) var(--sp-4);
    background: var(--surface-2);
    border-radius: var(--radius-md);
    font-size: var(--fs-13);
    color: var(--ink-2);
    white-space: pre-wrap;
    word-break: break-word;
  }

  &__actions {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    padding: var(--sp-3) var(--sp-4);
  }

  &__buttons {
    display: flex;
    gap: var(--sp-2);

    > * {
      flex: 1;
    }
  }
}
</style>
