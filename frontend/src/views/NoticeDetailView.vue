<script setup lang="ts">
// 提醒详情（票 01，会话行随票 05 收尾）：按类型分派的标题与图标、会话
// 行、时间、“等待中 / 等待已结束”标签与正文全文；值守等待中的
// turn_finished 给出与收件箱卡片相同的“发送并继续 / 结束等待”。打开时
// 未读才标已读。挂起状态随 notice.updated 事件刷新（票 08，spec 4.7）：
// 本条 id 的更新补丁到 store 后原地合并，不再 5 秒轮询补拉。会话行直接
// 用条目自带的 session 块（票 03）渲染，不再调会话接口。票 70 起“发送
// 并继续”改走插话（useHoldInterject：签名经远程助手验证）。
import { computed, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showToast, showSuccessToast } from 'vant'
import { ApiError } from '@/api/client'
import { endNoticeHold, getNotice, markNoticeRead } from '@/api/endpoints'
import type { NoticeItem } from '@/api/schema'
import { formatDate } from '@/utils/format'
import AppHeader from '@/components/AppHeader.vue'
import SessionChip from '@/components/SessionChip.vue'
import { useNoticesStore } from '@/stores/notices'
import { isHoldActive } from '@/notices/hold'
import { renderMarkdown } from '@/notices/markdown'
import { noticeViewOf } from '@/notices/view'
import { useHoldInterject } from '@/notices/useHoldInterject'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
const notices = useNoticesStore()

const noticeID = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
const notice = ref<NoticeItem | null>(null)
const missing = ref(false)
const loadFailed = ref(false)
const reply = ref('')
const acting = ref(false)
// markedRead 防重复：打开未读提醒只标一次已读。
const markedRead = ref(false)

// 留话组合式函数（票 70）：按本条提醒的会话行 ID 查详情与远程助手，发送
// 走插话接口；说明键给默认提示之外的离线/没装 hook/选不到助手原因。
const {
  noteKey: holdNoteKey,
  disabled: holdDisabled,
  sending: holdSending,
  send: holdSend,
} = useHoldInterject({
  sessionID: () => notice.value?.session_id ?? '',
  t,
  toast: showToast,
})

// holdActive 与收件箱待处理卡片同一判定（notices/hold.ts）。
const holdActive = computed(() => {
  const row = notice.value
  if (row === null) return false
  return isHoldActive({ kind: row.kind, createdAt: row.created_at, holdEndedAt: row.hold_ended_at ?? null })
})

// noticeViewOf 与收件箱行同一套类型映射（票 04 抽到 notices/view 共用）：
// turn_failed 红、permission_prompt_seen 琥珀、其余用 title 原样。
const view = computed(() => {
  const row = notice.value
  if (row === null) return null
  return noticeViewOf(row, t)
})

// 正文是 hook/机器产出的不可信 markdown（Claude 的最后一轮回复）：经
// renderMarkdown（先 marked 解析、后 DOMPurify 白名单消毒，见
// notices/markdown.ts）后才可进 v-html；单行预览（NoticeRow）不受影响，
// 仍是纯文本截断。
const renderedBody = computed(() => renderMarkdown(notice.value?.body ?? ''))

// sessionChip（票 01 收尾，spec 4.5/9）：会话行用条目自带的 session 块
// 渲染；块缺失（旧服务端载荷）或 exists=false（会话行已被到期清理）时
// 没有可去的会话——名字与短标识都给空，SessionChip 降级为“会话已清理”，
// 整行不可点。映射与 NoticeRow 的 chip 同源，不另起一套。
const sessionChip = computed<{ name: string; shortKey: string; subAgent: boolean; exists: boolean } | null>(() => {
  const row = notice.value
  if (row === null) return null
  const block = row.session
  if (block === undefined || !block.exists) return { name: '', shortKey: '', subAgent: false, exists: false }
  return { name: block.display_name, shortKey: block.short_key, subAgent: block.sub_agent, exists: true }
})

onMounted(() => {
  load().catch(() => undefined)
})

// 本条 id 的 notice.updated 补丁（票 08，spec 4.7）：store 的 applyEvent
// 记下每条提醒的更新（条目不必在列表里，推送深链直进也能收到），这里
// 原地合并进当前条目——挂起结束或已读状态变化立即反映，不再轮询补拉。
const updatedPatch = computed(() => notices.updates[noticeID.value])
watch(updatedPatch, (patch) => {
  const row = notice.value
  if (row === null || patch === undefined) return
  notice.value = {
    ...row,
    read_at: patch.readAt !== undefined ? patch.readAt : row.read_at,
    hold_ended_at: patch.holdEndedAt !== undefined ? patch.holdEndedAt : row.hold_ended_at,
    session: patch.session !== undefined ? patch.session : row.session,
  }
})

async function load(): Promise<void> {
  if (noticeID.value === '') return
  try {
    const row = await getNotice(noticeID.value)
    missing.value = false
    loadFailed.value = false
    notice.value = row
    markReadOnce(row)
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

// sendReply 发送并继续：经共用留话函数给该会话留一句话（插话接口，创建
// “下一轮结束”指令），挂起中的 Stop 经总线立即送达（ADR-0008/0011）。
// 等待结束由 notice.updated 事件推回本页（票 08），无需手动补拉。
// 失败由 useHoldInterject toast，返回值 false 时保留草稿。发送在途时
// “结束等待”禁用（反之亦然），避免挂起先结束、留下的话却要等下一轮。
async function sendReply(): Promise<void> {
  const row = notice.value
  const text = reply.value.trim()
  if (row === null || text === '' || holdSending.value || acting.value) return
  const ok = await holdSend(text)
  if (!ok) return
  reply.value = ''
  showSuccessToast(t('inbox.stopPendingSent'))
  await load()
}

// endWait 结束这次值守等待：挂起中的 Stop 立即回空回应（ADR-0011）。
// 标记成功后的 notice.updated 事件会合并进本页（票 08）。
async function endWait(): Promise<void> {
  const row = notice.value
  if (row === null || acting.value || holdSending.value) return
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

// openSession 进会话详情的收件箱页签（票 05 的落点）：会话行已被到期
// 清理（exists=false）或块缺失时没有去处，点击直接忽略。
function openSession(): void {
  const row = notice.value
  if (row === null || row.session_id === '' || !sessionChip.value?.exists) return
  router.push(`/sessions/${row.session_id}`)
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

        <!-- 会话行（票 05 收尾）：条目自带 session 块，块缺失或
             exists=false 降级为“会话已清理”且整行不可点（spec 9）。 -->
        <button
          v-if="sessionChip !== null"
          type="button"
          class="notice-detail__session card"
          :class="{ 'notice-detail__session--gone': !sessionChip.exists }"
          data-testid="notice-session"
          @click="openSession"
        >
          <span class="notice-detail__session-main">
            <SessionChip :name="sessionChip.name" :short-key="sessionChip.shortKey" :sub-agent="sessionChip.subAgent" />
          </span>
          <van-icon v-if="sessionChip.exists" name="arrow" />
        </button>

        <!-- 正文走 v-html：内容必须先过 renderMarkdown 消毒（不可信来源）。 -->
        <p
          v-if="notice.body !== ''"
          class="notice-detail__body-text notice-detail__body-text--md"
          v-html="renderedBody"
        />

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
              :loading="holdSending"
              :disabled="reply.trim() === '' || holdDisabled || acting"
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
              :disabled="acting || holdSending"
              data-testid="notice-hold-end"
              @click="endWait"
            >
              {{ t('inbox.stopPendingEnd') }}
            </van-button>
          </div>
          <p class="notice-detail__note" data-testid="notice-hold-note">
            {{ holdNoteKey === '' ? t('inbox.stopPendingHint') : t(holdNoteKey) }}
          </p>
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

    .session-chip {
      min-width: 0;
    }
  }

  // 已清理：没有去处，弱化为纯文本，不再有可点的悬停感。
  &__session--gone {
    cursor: default;

    &:active {
      background: var(--surface);
    }
  }

  &__session-main {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 2px;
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

  // markdown 渲染版式：v-html 内容没有 scoped 属性，内部元素一律走
  // :deep()。关掉 base 类的 pre-wrap（块级元素之间的换行不再当作正文
  // 空白），段落/列表/代码块的间距与配色在这里集中给出。
  &__body-text--md {
    white-space: normal;
    line-height: 1.6;

    :deep(p) {
      margin: 0 0 var(--sp-2);

      &:last-child {
        margin-bottom: 0;
      }
    }

    :deep(h1),
    :deep(h2),
    :deep(h3),
    :deep(h4),
    :deep(h5),
    :deep(h6) {
      margin: var(--sp-3) 0 var(--sp-2);
      font-size: var(--fs-14);
      font-weight: 600;
      color: var(--ink-1);

      &:first-child {
        margin-top: 0;
      }
    }

    :deep(h1),
    :deep(h2) {
      font-size: var(--fs-16);
    }

    :deep(ul),
    :deep(ol) {
      margin: 0 0 var(--sp-2);
      padding-left: 20px;
    }

    :deep(li) {
      margin: 2px 0;
    }

    :deep(code) {
      padding: 1px 5px;
      border-radius: 4px;
      background: var(--surface);
      font-family: var(--font-mono);
      font-size: var(--fs-12);
    }

    :deep(pre) {
      margin: 0 0 var(--sp-2);
      padding: var(--sp-2) var(--sp-3);
      border-radius: var(--radius-md);
      background: var(--surface);
      overflow-x: auto;

      code {
        padding: 0;
        background: transparent;
      }
    }

    :deep(blockquote) {
      margin: 0 0 var(--sp-2);
      padding: 2px var(--sp-3);
      border-left: 3px solid var(--border-strong);
      color: var(--ink-3);
    }

    :deep(a) {
      color: var(--accent);
    }

    :deep(hr) {
      margin: var(--sp-3) 0;
      border: none;
      border-top: 1px solid var(--border);
    }

    :deep(table) {
      margin: 0 0 var(--sp-2);
      border-collapse: collapse;

      th,
      td {
        padding: 4px 8px;
        border: 1px solid var(--border);
      }
    }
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

  &__note {
    margin: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
  }
}
</style>
