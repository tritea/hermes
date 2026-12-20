<script setup lang="ts">
// 挂起横幅（票 67）：值守模式开着时 Stop 挂起等用户回话，本机行详情带
// interject.hold_until——对话顶部一行“电脑上的对话在等你回话，还剩 N 秒”，
// 可“结束等待”（沿用 ADR-0011 的 POST /notices/{id}/end，编排在工作台）。
// 倒计时每秒走一格（secondsLeft 纯函数）；到 0 显示 holdEnded 并收起按钮。
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { secondsLeft } from '@/components/chatInterjectModel'

const props = withDefaults(
  defineProps<{
    // 挂起结束时刻（RFC3339，详情 interject.hold_until）。
    until: string
    // “结束等待”请求在途：按钮转加载态并禁用，防重复提交。
    ending?: boolean
  }>(),
  { ending: false },
)

const emit = defineEmits<{ end: [] }>()

const { t } = useI18n({ useScope: 'global' })

// HOLD_TICK_MS 每秒走一格；nowTick 只是节拍，剩余秒数的计算在
// chatInterjectModel.secondsLeft（纯函数，单测直连）。
const HOLD_TICK_MS = 1000
const nowTick = ref(Date.now())
let timer: ReturnType<typeof setInterval> | null = null

onMounted(() => {
  timer = setInterval(() => {
    nowTick.value = Date.now()
  }, HOLD_TICK_MS)
})

onBeforeUnmount(() => {
  if (timer !== null) clearInterval(timer)
  timer = null
})

const left = computed(() => secondsLeft(props.until, nowTick.value))

function onEnd(): void {
  if (props.ending || left.value <= 0) return
  emit('end')
}
</script>

<template>
  <div class="chat-hold" role="status" data-testid="stop-hold-banner">
    <span v-if="left > 0" class="chat-hold__text" data-testid="stop-hold-countdown">
      {{ t('chatInterject.holdWaiting', { seconds: left }) }}
    </span>
    <span v-else class="chat-hold__text" data-testid="stop-hold-ended">{{ t('chatInterject.holdEnded') }}</span>
    <van-button
      v-if="left > 0"
      size="small"
      plain
      round
      :loading="props.ending"
      :disabled="props.ending"
      data-testid="stop-hold-end"
      @click="onEnd"
    >{{ t('chatInterject.endHold') }}</van-button>
  </div>
</template>

<style lang="scss" scoped>
// 横幅：对话区顶部一行安静的状态条（与 ChatFollowStatus 同族），警告底色
// 提示“电脑上的对话在等你”。
.chat-hold {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--sp-2);
  padding: var(--sp-1) var(--sp-3);
  margin: 0 auto var(--sp-2);
  max-width: 92%;
  border-radius: 999px;
  background: var(--warning-tint, var(--surface-2));
  color: var(--ink-2);
  font-size: var(--fs-12);

  &__text {
    font-variant-numeric: tabular-nums;
    min-width: 0;
    overflow-wrap: anywhere;
  }
}
</style>
