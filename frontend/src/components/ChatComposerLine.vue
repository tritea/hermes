<script setup lang="ts">
// 输入框上方临时一行（票 73 布局约束）：输入框上方最多一行、单行可横向
// 滚动；输入框下面不放任何东西。承载不能发话的原因与值守挂起倒计时 +
// 内联“结束等待”（不再在消息流顶部渲染横幅，避免顶动消息）。
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { secondsLeft } from '@/components/chatInterjectModel'

const props = withDefaults(
  defineProps<{
    // hintKey 不能发话的原因文案键（空串不渲染）。
    hintKey?: string
    // holdUntil 值守挂起结束时刻（RFC3339；空串不渲染挂起部分）。
    holdUntil?: string
    holdEnding?: boolean
  }>(),
  { hintKey: '', holdUntil: '', holdEnding: false },
)

const emit = defineEmits<{ endHold: [] }>()

const { t } = useI18n({ useScope: 'global' })

// 倒计时每秒走一格（secondsLeft 纯函数）；只在有 holdUntil 时挂定时器。
const nowTick = ref(Date.now())
let holdTimer: ReturnType<typeof setInterval> | null = null
const left = computed(() => (props.holdUntil === '' ? 0 : secondsLeft(props.holdUntil, nowTick.value)))
watch(
  () => props.holdUntil,
  (until) => {
    if (holdTimer !== null) {
      clearInterval(holdTimer)
      holdTimer = null
    }
    if (until === '') return
    nowTick.value = Date.now()
    holdTimer = setInterval(() => {
      nowTick.value = Date.now()
    }, 1000)
  },
  { immediate: true },
)
onBeforeUnmount(() => {
  if (holdTimer !== null) clearInterval(holdTimer)
  holdTimer = null
})

function onEndHold(): void {
  if (props.holdEnding || left.value <= 0) return
  emit('endHold')
}
</script>

<template>
  <div
    v-if="props.hintKey !== '' || props.holdUntil !== ''"
    class="chat-composer-line"
    data-testid="composer-line"
  >
    <span
      v-if="props.hintKey !== ''"
      class="chat-composer-line__hint"
      data-testid="composer-hint"
      :title="t(props.hintKey)"
    >{{ t(props.hintKey) }}</span>
    <template v-if="props.holdUntil !== ''">
      <span
        v-if="left > 0"
        class="chat-composer-line__hint"
        data-testid="stop-hold-countdown"
        :title="t('chatInterject.holdWaiting', { seconds: left })"
      >{{ t('chatInterject.holdWaiting', { seconds: left }) }}</span>
      <span v-else class="chat-composer-line__hint" data-testid="stop-hold-ended">{{ t('chatInterject.holdEnded') }}</span>
      <button
        v-if="left > 0"
        type="button"
        class="chat-composer-line__hold-end"
        :disabled="props.holdEnding"
        data-testid="stop-hold-end"
        @click="onEndHold"
      >{{ t('chatInterject.endHold') }}</button>
    </template>
  </div>
</template>

<style lang="scss" scoped>
// 单行、内容长可横向滚动；文字不浅于第三档灰。
.chat-composer-line {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  margin: 0 0 var(--sp-1);
  font-size: var(--fs-12);
  color: var(--ink-3);
  white-space: nowrap;
  overflow-x: auto;
  scrollbar-width: none;

  &__hint {
    flex: none;
    font-size: var(--fs-12);
    color: var(--ink-3);
    white-space: nowrap;
  }

  &__hold-end {
    flex: none;
    border: 1px solid var(--border-strong);
    border-radius: 999px;
    background: var(--surface);
    color: var(--ink-2);
    font-size: var(--fs-12);
    padding: 2px var(--sp-2);
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover:not(:disabled) {
      background: var(--surface-2);
      color: var(--ink-1);
    }

    &:disabled {
      opacity: 0.5;
      cursor: default;
    }
  }
}
</style>
