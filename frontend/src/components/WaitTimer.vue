<script setup lang="ts">
// 等待计时：已等待多久 + 等待窗口剩余秒数（本地逐秒走动，收到事件时
// 由父组件刷新 props 实现重同步）。窗口已过或没有截止时间时只显示已等待。
// 数字用 tabular-nums，秒表跳动不抖版。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { elapsedSecondsOf, formatClock, secondsLeftOf } from '@/utils/format'
import { useTicker } from '@/utils/ticker'

const props = withDefaults(
  defineProps<{
    createdAt: string
    waitUntil: string | null
    secondsLeft: number
    // compact：隐去“已等待”前缀（外层标题已表达），只留表盘与剩余窗口。
    compact?: boolean
  }>(),
  { compact: false },
)

const { t } = useI18n({ useScope: 'global' })
const now = useTicker()

const elapsed = computed(() => formatClock(elapsedSecondsOf(props.createdAt, now.value)))
const left = computed(() => {
  if (props.waitUntil === null) return 0
  return secondsLeftOf(props.waitUntil, now.value)
})
const windowClosed = computed(() => props.waitUntil !== null && left.value === 0)
// urgent 窗口临近（<60s）时计时转暖色提醒。
const urgent = computed(() => props.waitUntil !== null && !windowClosed.value && left.value < 60)
</script>

<template>
  <span class="wait-timer tabular" :class="{ 'wait-timer--urgent': urgent }" data-testid="wait-timer">
    <span class="wait-timer__clock"><van-icon name="clock-o" />{{ props.compact ? '' : `${t('request.waitedFor')} ` }}{{ elapsed }}</span>
    <span v-if="props.waitUntil !== null && !windowClosed" class="wait-timer__left">{{ t('request.windowLeft') }} {{ formatClock(left) }}</span>
    <span v-if="windowClosed" class="wait-timer__closed">{{ t('request.windowClosed') }}</span>
  </span>
</template>

<style lang="scss" scoped>
.wait-timer {
  display: inline-flex;
  align-items: center;
  gap: var(--sp-1);
  font-size: var(--fs-12);
  color: var(--ink-3);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;

  &__clock {
    display: inline-flex;
    align-items: center;
    gap: 3px;

    .van-icon {
      font-size: 12px;
    }
  }

  &__left {
    padding: 1px 6px;
    border-radius: 6px;
    background: var(--accent-tint);
    color: var(--accent-strong);
    font-weight: 600;
  }

  &--urgent &__left {
    background: var(--danger-tint);
    color: var(--danger);
  }

  &__closed {
    color: var(--danger);
    font-weight: 500;
  }
}
</style>
