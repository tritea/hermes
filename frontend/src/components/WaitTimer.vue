<script setup lang="ts">
// 等待计时：已等待多久 + 等待窗口剩余秒数（本地逐秒走动，收到事件时
// 由父组件刷新 props 实现重同步）。窗口已过或没有截止时间时只显示已等待。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { elapsedSecondsOf, formatClock, secondsLeftOf } from '@/utils/format'
import { useTicker } from '@/utils/ticker'

const props = defineProps<{
  createdAt: string
  waitUntil: string | null
  secondsLeft: number
}>()

const { t } = useI18n({ useScope: 'global' })
const now = useTicker()

const elapsed = computed(() => formatClock(elapsedSecondsOf(props.createdAt, now.value)))
const left = computed(() => {
  if (props.waitUntil === null) return 0
  return secondsLeftOf(props.waitUntil, now.value)
})
const windowClosed = computed(() => props.waitUntil !== null && left.value === 0)
</script>

<template>
  <span class="wait-timer" data-testid="wait-timer">
    <span>{{ t('request.waitedFor') }} {{ elapsed }}</span>
    <span v-if="props.waitUntil !== null && !windowClosed" class="wait-timer__left">
      · {{ t('request.windowLeft') }} {{ formatClock(left) }}
    </span>
    <span v-if="windowClosed" class="wait-timer__closed">· {{ t('request.windowClosed') }}</span>
  </span>
</template>

<style lang="scss" scoped>
.wait-timer {
  color: var(--van-text-color-2, #646566);
  font-size: 12px;
  font-variant-numeric: tabular-nums;

  &__left {
    color: var(--van-primary-color, #1989fa);
  }

  &__closed {
    color: var(--van-danger-color, #ee0a24);
  }
}
</style>
