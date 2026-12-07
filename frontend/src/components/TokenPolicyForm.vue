<script setup lang="ts">
// Token 值守策略表单（ADR-0007）：值守开关、四个事件接入开关与挂起
// 时长。创建页与列表内编辑面板共用；所有修改都发出新对象，不就地改
// 传入的 modelValue。
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { EventKey, TokenPolicy } from '@/api/schema'
import { eventKeys } from '@/api/schema'

const HOLD_MIN = 15
const HOLD_MAX = 600

const props = defineProps<{ modelValue: TokenPolicy; busy?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: TokenPolicy] }>()

const { t } = useI18n({ useScope: 'global' })

const eventLabelKeys: Record<EventKey, string> = {
  'permission-request': 'tokens.eventPermission',
  stop: 'tokens.eventStop',
  'user-prompt-submit': 'tokens.eventUserPrompt',
  'session-end': 'tokens.eventSessionEnd',
}

// holdText 是输入框的原始文本：空串或越界时先不写回模型，失焦时恢复
// 到最近一次有效值，避免把非法数字提交给服务端。
const holdText = ref(String(props.modelValue.stop_hold_seconds))

watch(
  () => props.modelValue.stop_hold_seconds,
  (value) => {
    if (Number(holdText.value) !== value) holdText.value = String(value)
  },
)

function patch(next: Partial<TokenPolicy>): void {
  emit('update:modelValue', { ...props.modelValue, ...next })
}

function onWatchChange(value: boolean | number | string): void {
  patch({ watch_mode: value === true })
}

function onEventChange(key: EventKey, value: boolean | number | string): void {
  patch({ event_policy: { ...props.modelValue.event_policy, [key]: value === true } })
}

function onHoldInput(value: string | number): void {
  const raw = String(value)
  holdText.value = raw
  const n = Number(raw)
  if (Number.isInteger(n) && n >= HOLD_MIN && n <= HOLD_MAX) {
    patch({ stop_hold_seconds: n })
  }
}

function onHoldBlur(): void {
  holdText.value = String(props.modelValue.stop_hold_seconds)
}
</script>

<template>
  <div class="token-policy">
    <van-cell-group inset>
      <van-cell :title="t('tokens.watchMode')" :label="t('tokens.watchHint')">
        <template #right-icon>
          <van-switch
            size="20"
            :model-value="modelValue.watch_mode"
            :disabled="busy"
            data-testid="policy-watch"
            @update:model-value="onWatchChange"
          />
        </template>
      </van-cell>
      <van-cell class="token-policy__heading" :title="t('tokens.eventsTitle')" :label="t('tokens.eventHint')" />
      <van-cell v-for="key in eventKeys" :key="key" :title="t(eventLabelKeys[key])">
        <template #right-icon>
          <van-switch
            size="20"
            :model-value="modelValue.event_policy[key]"
            :disabled="busy"
            :data-testid="`policy-event-${key}`"
            @update:model-value="(value: boolean | number | string) => onEventChange(key, value)"
          />
        </template>
      </van-cell>
      <van-field
        :label="t('tokens.stopHold')"
        type="digit"
        inputmode="numeric"
        :model-value="holdText"
        :disabled="busy"
        placeholder="300"
        data-testid="policy-hold"
        @update:model-value="onHoldInput"
        @blur="onHoldBlur"
      >
        <template #extra>
          <span class="token-policy__unit">{{ t('tokens.unitSeconds') }}</span>
        </template>
      </van-field>
    </van-cell-group>
    <p class="token-policy__hint">{{ t('tokens.stopHoldRule') }}</p>
  </div>
</template>

<style lang="scss" scoped>
.token-policy {
  &__heading {
    background: var(--surface-2);
  }

  &__unit {
    font-size: var(--fs-13);
    color: var(--ink-3);
    padding-left: var(--sp-1);
  }

  &__hint {
    margin: var(--sp-2) var(--sp-1) 0;
    font-size: var(--fs-12);
    line-height: 1.6;
    color: var(--ink-3);
  }
}
</style>