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
    <span class="risk-flags__title">{{ t('request.riskTitle') }}</span>
    <van-tag v-for="flag in props.flags" :key="flag" type="danger" size="large" class="risk-flags__tag">
      {{ labelOf(flag) }}
    </van-tag>
  </div>
</template>

<style lang="scss" scoped>
.risk-flags {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin: 8px 0;

  &__title {
    color: var(--van-danger-color, #ee0a24);
    font-size: 13px;
    font-weight: 600;
    margin-right: 2px;
  }

  &__tag {
    font-weight: 600;
  }
}
</style>
