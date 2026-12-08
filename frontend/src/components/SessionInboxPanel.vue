<script setup lang="ts">
// 会话详情的收件箱页签（票 05，spec 4.3）：本会话的待处理请求、值守
// 等待卡片与最近的提醒。数据全部来自全局 requests/notices store 按会话
// ID 过滤——长轮询（realtime/wiring）已把 request.*、notice.* 事件喂进
// 这两个 store，本面板只做响应式投影，不新增任何接口调用。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import EmptyState from '@/components/EmptyState.vue'
import NoticeRow from '@/components/NoticeRow.vue'
import RequestCard from '@/components/RequestCard.vue'
import StopPendingCard from '@/components/StopPendingCard.vue'
import { isHoldActive } from '@/notices/hold'
import { useNoticesStore } from '@/stores/notices'
import type { NoticesEntry } from '@/stores/notices'
import { useRequestsStore } from '@/stores/requests'

const props = defineProps<{ sessionID: string }>()

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()
const requests = useRequestsStore()
const notices = useNoticesStore()

// timeOf ISO 时间转毫秒；解析失败按 0（最旧），脏数据不炸排序。
function timeOf(iso: string): number {
  const at = Date.parse(iso)
  return Number.isNaN(at) ? 0 : at
}

// compareCreatedDesc 与 views/inbox/inboxGroups 同一排序规则：创建时间
// 倒序，时间相同按 id 升序收尾，顺序与输入顺序无关、可复现。
function compareCreatedDesc<T>(createdAt: (item: T) => string, id: (item: T) => string): (a: T, b: T) => number {
  return (a, b) => {
    const diff = timeOf(createdAt(b)) - timeOf(createdAt(a))
    if (diff !== 0) return diff
    const aID = id(a)
    const bID = id(b)
    return aID < bID ? -1 : aID > bID ? 1 : 0
  }
}

// 只认 session.id 等于当前会话的请求；filter 已产出新数组，sort 不碰 store。
const pendingRequests = computed(() =>
  requests.items
    .filter((it) => it.session.id === props.sessionID)
    .sort(compareCreatedDesc((r) => r.created_at, (r) => r.id)),
)

// 值守等待：仅本会话且窗口未结束（与收件箱卡片同一判定，notices/hold.ts）。
const stopPending = computed(() => notices.items.filter((it) => it.sessionId === props.sessionID && isHoldActive(it)))

// 最近的提醒：本会话的全部条目（含已读），保持 store 的时间倒序。
const recentNotices = computed(() => notices.items.filter((it) => it.sessionId === props.sessionID))

// allQuiet 三个分区都没有内容：整个会话没事，用整页空态替代分区空态。
const allQuiet = computed(
  () => pendingRequests.value.length === 0 && stopPending.value.length === 0 && recentNotices.value.length === 0,
)

// booting 只在“目前还没有任何内容”且 store 仍在加载时为真：首拉未完成
// 时不闪空态；有内容之后即使 store 在后台补拉也不再转圈。
const booting = computed(() => allQuiet.value && (requests.loading || notices.loading))

// readNotice 与收件箱同一行为（票 01）：未读标一次已读，跳提醒详情；
// 已读的再点只跳转，不重复标。
function readNotice(item: NoticesEntry): void {
  if (item.readAt === null) notices.markRead(item.id).catch(() => undefined)
  router.push(`/notices/${item.id}`)
}
</script>

<template>
  <div class="session-inbox" data-testid="session-inbox-tab">
    <van-loading v-if="booting" class="session-inbox__loading" />

    <!-- 整页空态：三个分区都没内容才算“这个会话没事” -->
    <EmptyState v-else-if="allQuiet" compact :text="t('sessions.inboxEmpty')" data-testid="session-inbox-empty" />

    <template v-else>
      <!-- 待处理请求（创建时间倒序；跳转由 RequestCard 自理） -->
      <div v-if="pendingRequests.length === 0" class="session-inbox__quiet" data-testid="session-inbox-requests-empty">
        {{ t('sessions.inboxRequestsEmpty') }}
      </div>
      <div v-else>
        <RequestCard v-for="item in pendingRequests" :key="item.id" :item="item" />
      </div>

      <!-- 值守等待：不设空态，没有就整块消失 -->
      <StopPendingCard v-for="item in stopPending" :key="item.id" :item="item" />

      <!-- 最近的提醒：点击标已读并进提醒详情 -->
      <div v-if="recentNotices.length === 0" class="session-inbox__quiet" data-testid="session-inbox-notices-empty">
        {{ t('sessions.inboxNoticesEmpty') }}
      </div>
      <div v-else class="session-inbox__notices card">
        <NoticeRow v-for="item in recentNotices" :key="item.id" :item="item" @open="readNotice(item)" />
      </div>
    </template>
  </div>
</template>

<style lang="scss" scoped>
.session-inbox {
  &__loading {
    padding: var(--sp-6);
    text-align: center;
  }

  // 分区空态：虚线框弱提示，与收件箱的分区空态同一形态。
  &__quiet {
    margin-bottom: var(--sp-3);
    padding: var(--sp-4);
    border: 1px dashed var(--border);
    border-radius: var(--radius-md);
    font-size: var(--fs-13);
    color: var(--ink-4);
    text-align: center;
  }

  &__notices {
    overflow: hidden;
  }
}
</style>
