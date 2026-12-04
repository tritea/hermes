<script setup lang="ts">
// 收件箱（system-design 第 7 节“/ 收件箱”）：待处理的请求 + 最近的提醒。
// 挂载时全量拉一次 pending 列表与提醒列表；后续由长轮询事件增量维护
//（realtime wiring → requests/notices store）。点开提醒即标记已读。
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import RequestCard from '@/components/RequestCard.vue'
import { useRequestsStore } from '@/stores/requests'
import { useNoticesStore } from '@/stores/notices'

const { t } = useI18n({ useScope: 'global' })
const requests = useRequestsStore()
const notices = useNoticesStore()

const loadFailed = ref(false)

onMounted(() => {
  refresh().catch(() => undefined)
  notices.load().catch(() => undefined)
})

async function refresh(): Promise<void> {
  loadFailed.value = false
  try {
    await requests.refreshPending()
  } catch (err) {
    loadFailed.value = true
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

const pendingItems = computed(() => requests.items)
const noticeItems = computed(() => notices.items)

function noticeTitle(title: string): string {
  return title !== '' ? title : t('inbox.notices')
}

// readNotice 打开（点击）一条提醒：标记已读。
function readNotice(id: string): void {
  notices.markRead(id).catch(() => undefined)
}
</script>

<template>
  <div class="inbox-page">
    <van-nav-bar :title="t('inbox.title')" />
    <div>
      <div class="inbox-page__section">
        <div class="inbox-page__section-head">
          <h2>{{ t('inbox.pending') }}</h2>
          <van-button size="small" plain :loading="requests.loading" data-testid="inbox-refresh" @click="refresh">
            {{ t('common.refresh') }}
          </van-button>
        </div>

        <van-loading v-if="requests.loading && !requests.loadedOnce" class="inbox-page__loading" />
        <van-empty v-else-if="loadFailed" :description="t('common.loadFailed')">
          <van-button size="small" plain @click="refresh">{{ t('common.retry') }}</van-button>
        </van-empty>
        <van-empty v-else-if="pendingItems.length === 0" data-testid="inbox-empty" :description="t('inbox.empty')" />
        <div v-else class="inbox-page__list" data-testid="inbox-list">
          <RequestCard v-for="item in pendingItems" :key="item.id" :item="item" />
        </div>
      </div>

      <div class="inbox-page__section">
        <h2>{{ t('inbox.notices') }}</h2>
        <van-empty v-if="noticeItems.length === 0" :description="t('inbox.noticesEmpty')" />
        <div v-else class="inbox-page__notices" data-testid="inbox-notices">
          <van-cell
            v-for="item in noticeItems"
            :key="item.id"
            :title="noticeTitle(item.title)"
            :label="item.body"
            :class="{ 'inbox-page__notice--unread': item.readAt === null }"
            data-testid="inbox-notice"
            @click="readNotice(item.id)"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.inbox-page {
  padding-bottom: 60px; // 给底部 tabbar 留位

  &__section {
    padding: 8px 12px;

    h2 {
      font-size: 15px;
      margin: 8px 0;
    }
  }

  &__section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;

    h2 {
      margin: 8px 0;
    }
  }

  &__loading {
    padding: 24px;
    text-align: center;
  }

  &__notice--unread {
    :deep(.van-cell__title) {
      font-weight: 600;
    }
  }
}
</style>
