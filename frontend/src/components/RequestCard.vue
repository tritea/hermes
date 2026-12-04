<script setup lang="ts">
// 收件箱卡片（system-design 第 7 节“/ 收件箱”）：待处理请求的摘要、
// 来源 Token、工作目录与等待计时；命中高风险写法时红色提示。点开进详情。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import type { RequestSummary } from '@/api/schema'
import { viewKindOf } from '@/api/requestContent'
import WaitTimer from '@/components/WaitTimer.vue'

const props = defineProps<{ item: RequestSummary }>()

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()

const kindLabel = computed(() => {
  const map: Record<string, string> = {
    permission: t('request.kindPermission'),
    question: t('request.kindQuestion'),
    plan: t('request.kindPlan'),
  }
  return map[viewKindOf(props.item.kind)] ?? props.item.kind
})

function open(): void {
  router.push(`/requests/${props.item.id}`)
}
</script>

<template>
  <van-cell class="request-card" data-testid="request-card" clickable @click="open">
    <template #title>
      <div class="request-card__head">
        <van-tag plain type="primary">{{ kindLabel }}</van-tag>
        <span class="request-card__tool">{{ props.item.tool_name }}</span>
        <WaitTimer
          :created-at="props.item.created_at"
          :wait-until="props.item.wait_until ?? null"
          :seconds-left="props.item.seconds_left"
        />
      </div>
      <div class="request-card__summary">{{ props.item.summary }}</div>
      <div class="request-card__meta">
        <span>{{ t('request.sourceToken') }}: {{ props.item.token.name }}</span>
        <span class="request-card__cwd">{{ props.item.session.cwd }}</span>
      </div>
    </template>
    <template #right-icon>
      <van-icon name="arrow" />
    </template>
  </van-cell>
</template>

<style lang="scss" scoped>
.request-card {
  border-radius: 8px;
  margin-bottom: 8px;

  &__head {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }

  &__tool {
    font-weight: 600;
  }

  &__summary {
    font-size: 13px;
    color: var(--van-text-color, #323233);
    margin: 4px 0;
    white-space: pre-wrap;
    word-break: break-all;
    // 列表里两行预览：完整命令在详情页，永不截断。
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  &__meta {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
    font-size: 12px;
    color: var(--van-text-color-2, #646566);
  }

  &__cwd {
    word-break: break-all;
  }
}
</style>
