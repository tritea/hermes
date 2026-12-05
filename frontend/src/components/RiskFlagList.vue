<script setup lang="ts">
// 高风险写法红色提示（system-design 第 4 节清单、第 7 节“命中高风险写法
// 时红色提示”）。清单来自后端 risk_flags；未知标记按原文展示。
import { useI18n } from 'vue-i18n'

const props = defineProps<{ flags: string[] }>()

const { t, te } = useI18n({ useScope: 'global' })

function labelOf(flag: string): string {
  const key = `risk.${flag}`
  return te(key) ? t(key) : flag
}
</script>

<template>
  <div v-if="props.flags.length > 0" class="risk-flags" data-testid="risk-flags">
    <span class="risk-flags__title"><van-icon name="warning-o" />{{ t('request.riskTitle') }}</span>
    <span v-for="flag in props.flags" :key="flag" class="risk-flags__chip">
      {{ labelOf(flag) }}
    </span>
  </div>
</template>

<style lang="scss" scoped>
.risk-flags {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin: var(--sp-2) 0;
  padding: 8px 10px;
  background: var(--danger-tint);
  border: 1px solid rgba(229, 72, 77, 0.18);
  border-radius: var(--radius-sm);

  &__title {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    color: var(--danger);
    font-size: var(--fs-12);
    font-weight: 600;
    margin-right: 2px;
  }

  &__chip {
    font-size: var(--fs-12);
    font-weight: 600;
    color: var(--danger-strong);
    background: var(--surface);
    border-radius: 6px;
    padding: 2px 8px;
  }
}
</style>
