<script setup lang="ts">
// 输入区上方的两行短提示（票 73 统一输入）：只留“已暂停”与签名被阻
// （需配对/HTTPS）两条——已结束、离线、正在生成/并入当前轮等说明随统一
// 输入退场（离线/无可用助手收敛成工作台的一行小提示；其余不再占输入区）。
// 纯展示：条件与 ChatComposer 的禁用语义对应。
import { useI18n } from 'vue-i18n'
import type { ProxySigningState } from '@/security/sessionSigning'

const props = withDefaults(
  defineProps<{
    paused?: boolean
    signing?: ProxySigningState
  }>(),
  {
    paused: false,
    signing: () => ({ proxyFP: '', requireSigned: '', paired: false, blocked: false, needsHTTPS: false }),
  },
)

const { t } = useI18n({ useScope: 'global' })
</script>

<template>
  <span v-if="props.paused" class="session-chat__paused" data-testid="chat-paused">
    {{ t('sessions.chatPaused') }}
  </span>
  <span v-if="props.signing.blocked" class="session-chat__blocked" data-testid="chat-signing-blocked">
    {{ t(props.signing.needsHTTPS ? 'sessions.chatNeedsHTTPS' : 'sessions.chatNeedsPairing') }}
  </span>
</template>

<style lang="scss" scoped>
// 与 SessionChatPanel.scss 的输入区提示同形（类名契约保留；多根片段直接
// 作为输入区 flex 列的子项，align-self 生效）。
.session-chat__blocked {
  display: block;
  margin-bottom: var(--sp-2);
  padding: var(--sp-1) var(--sp-2);
  border-radius: var(--radius-sm);
  background: var(--warning-tint);
  color: var(--warning);
  font-size: var(--fs-12);
}

.session-chat__paused {
  display: block;
  margin-bottom: var(--sp-2);
  padding: var(--sp-1) var(--sp-2);
  border-radius: var(--radius-sm);
  background: var(--warning-tint);
  color: var(--warning);
  font-size: var(--fs-12);
}
</style>
