<script setup lang="ts">
// 收件箱卡片（system-design 第 7 节“/ 收件箱”）：待处理请求的摘要、
// 来源 Token、工作目录与等待计时；点开进详情。
// 视觉：白卡、圆角 12、极软投影；左缘 3px 色条按请求类型取语义色。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import type { RequestSummary } from '@/api/schema'
import { viewKindOf } from '@/api/requestContent'
import WaitTimer from '@/components/WaitTimer.vue'

const props = withDefaults(defineProps<{ item: RequestSummary; selected?: boolean }>(), { selected: false })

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

// stripeClass 决定左缘色条：列表摘要没有 risk_flags（那是详情字段），
// 按请求类型取语义色；风险红提示在详情页的 RiskFlagList 呈现。
const stripeClass = computed(() => {
  const kind = viewKindOf(props.item.kind)
  if (kind === 'question') return 'request-card--question'
  if (kind === 'plan') return 'request-card--plan'
  return 'request-card--permission'
})

function open(): void {
  router.push(`/requests/${props.item.id}`)
}
</script>

<template>
  <article
    class="request-card card card--hover"
    :class="[stripeClass, { 'request-card--selected': props.selected }]"
    data-testid="request-card"
    :data-selected="props.selected ? 'true' : 'false'"
    role="button"
    tabindex="0"
    @click="open"
    @keydown.enter="open"
  >
    <div class="request-card__head">
      <span class="request-card__kind">{{ kindLabel }}</span>
      <span class="request-card__tool">{{ props.item.tool_name }}</span>
      <WaitTimer
        class="request-card__timer"
        :created-at="props.item.created_at"
        :wait-until="props.item.wait_until ?? null"
        :seconds-left="props.item.seconds_left"
      />
    </div>
    <div class="request-card__summary">{{ props.item.summary }}</div>
    <div class="request-card__meta">
      <span class="request-card__token"><van-icon name="user-o" />{{ props.item.token.name }}</span>
      <span class="request-card__cwd"><van-icon name="location-o" />{{ props.item.session.cwd }}</span>
    </div>
  </article>
</template>

<style lang="scss" scoped>
.request-card {
  position: relative;
  padding: 12px 14px 12px 17px;
  margin-bottom: var(--sp-3);
  cursor: pointer;
  overflow: hidden;

  // 左缘 3px 色条：类型语义色，风险时红。
  &::before {
    content: '';
    position: absolute;
    left: 0;
    top: 10px;
    bottom: 10px;
    width: 3px;
    border-radius: 3px;
    background: var(--accent);
  }

  &--permission::before {
    background: var(--accent);
  }

  &--question::before {
    background: var(--warning);
  }

  &--plan::before {
    background: var(--success);
  }

  &--risk::before {
    background: var(--danger);
  }

  // J/K 选中的卡片（票 P2-04）：主色描边，与 hover 区分。
  &--selected {
    outline: 2px solid var(--accent);
    outline-offset: -1px;
    background: var(--accent-tint);
  }

  &__head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    flex-wrap: wrap;
  }

  &__kind {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--accent-strong);
    background: var(--accent-tint);
    border-radius: 6px;
    padding: 2px 8px;

    .request-card--question & {
      color: var(--warning);
      background: var(--warning-tint);
    }

    .request-card--plan & {
      color: var(--success);
      background: var(--success-tint);
    }

    .request-card--risk & {
      color: var(--danger);
      background: var(--danger-tint);
    }
  }

  &__tool {
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    font-family: var(--font-mono);
  }

  &__timer {
    margin-left: auto;
  }

  &__summary {
    font-size: var(--fs-13);
    line-height: 1.55;
    color: var(--ink-1);
    margin: 6px 0 8px;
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
    align-items: center;
    gap: var(--sp-3);
    flex-wrap: wrap;
    font-size: var(--fs-12);
    color: var(--ink-3);

    .van-icon {
      font-size: 12px;
      margin-right: 4px;
      vertical-align: -1px;
    }
  }

  &__cwd {
    word-break: break-all;
  }
}
</style>
