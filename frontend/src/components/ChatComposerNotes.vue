<script setup lang="ts">
// 票 68 回归补充：输入区上方的内联提示（从 SessionChatPanel 默认输入区抽出，
// 工作台 composer 槽与面板默认输入区共用）——远程助手暂停、签名被阻（需
// 配对/HTTPS）、会话已结束、助手离线、正在生成与将并入当前轮的标注。条件
// 与 ChatComposer 的禁用/停止语义一一对应；纯展示。
import { useI18n } from 'vue-i18n'
import type { ProxySigningState } from '@/security/sessionSigning'

const props = withDefaults(
  defineProps<{
    paused?: boolean
    signing?: ProxySigningState
    ended?: boolean
    remote?: boolean
    agentOffline?: boolean
    running?: boolean
    stopRequested?: boolean
  }>(),
  {
    paused: false,
    ended: false,
    remote: false,
    agentOffline: false,
    running: false,
    stopRequested: false,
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
  <span v-if="props.ended && !props.remote" class="session-chat__ended" data-testid="chat-ended">
    {{ t('sessions.chatEnded') }}
  </span>
  <span v-else-if="props.ended && props.agentOffline" class="session-chat__ended" data-testid="chat-agent-offline">
    {{ t('sessions.chatAgentOffline') }}
  </span>
  <template v-else-if="props.running">
    <span v-if="!props.stopRequested" class="session-chat__generating" data-testid="chat-generating">
      <span class="session-chat__generating-dots" aria-hidden="true">●</span>
      {{ t('sessions.chatGenerating') }}
    </span>
    <span class="session-chat__steering" data-testid="chat-steering">{{ t('sessions.chatSteering') }}</span>
  </template>
</template>

<style lang="scss" scoped>
// 与 SessionChatPanel.scss 的输入区提示同形（类名契约保留；多根片段直接
// 作为输入区 flex 列的子项，align-self 生效）。
.session-chat__steering,
.session-chat__ended {
  align-self: flex-end;
  font-size: var(--fs-12);
  color: var(--ink-3);
}

.session-chat__generating {
  align-self: flex-end;
  display: inline-flex;
  align-items: center;
  gap: var(--sp-1);
  font-size: var(--fs-12);
  color: var(--accent-strong);
}

.session-chat__generating-dots {
  font-size: 8px;
  color: var(--accent);
  animation: chat-breathe 1.2s ease-in-out infinite;
}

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

@keyframes chat-breathe {
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .session-chat__generating-dots {
    animation: none;
  }
}
</style>