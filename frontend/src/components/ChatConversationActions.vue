<script setup lang="ts">
// 票 68：对话页输入框下方的动作区（规划 §3 C3.3，替代 ChatHookContinue）。
// 渲染：网页上在跑 → “在电脑上继续”；继续网页/留话且可续开 → “复制一份
// 继续”（次级）；没有可用助手 → noAgent 说明；远程助手离线 → 离线说明；
// 留话形态却不可插话（没装 hook）→ noHook 说明。纯展示：动作流程在
// useChatContinueOnComputer / 工作台。
import { useI18n } from 'vue-i18n'
import type { ConversationDriver } from '@/api/conversationSchema'
import type { ComposerMode } from '@/components/conversationModel'

const props = withDefaults(
  defineProps<{
    mode: ComposerMode
    driver: ConversationDriver
    agentOnline: boolean
    canFork?: boolean
    busy?: boolean
    interjectUnavailable?: boolean
  }>(),
  { canFork: false, busy: false, interjectUnavailable: false },
)

const emit = defineEmits<{ continueComputer: []; fork: [] }>()

const { t } = useI18n({ useScope: 'global' })
</script>

<template>
  <div class="chat-conversation-actions" data-testid="conversation-actions">
    <p v-if="props.mode === 'none'" class="chat-conversation-actions__note" data-testid="conversation-no-agent">
      {{ t('chatConversation.noAgent') }}
    </p>
    <template v-else>
      <van-button
        v-if="props.driver === 'web_running'"
        size="small"
        type="primary"
        :loading="props.busy"
        :disabled="props.busy"
        data-testid="conversation-continue-computer"
        @click="emit('continueComputer')"
      >{{ t('chatConversation.continueOnComputer') }}</van-button>
      <van-button
        v-if="props.canFork"
        size="small"
        plain
        type="primary"
        :loading="props.busy"
        :disabled="props.busy"
        data-testid="conversation-fork"
        @click="emit('fork')"
      >{{ t('chatConversation.fork') }}</van-button>
      <p
        v-if="props.mode === 'interject' && props.interjectUnavailable"
        class="chat-conversation-actions__note"
        data-testid="conversation-interject-unavailable"
      >
        {{ t('chatInterject.noHook') }}
      </p>
      <p v-if="!props.agentOnline" class="chat-conversation-actions__note" data-testid="conversation-offline">
        {{ t('chatConversation.stateOfflineNote') }}
      </p>
    </template>
  </div>
</template>

<style lang="scss" scoped>
// 动作区：居中收拢的一行按钮/说明，不与消息流抢空间；说明不浅于第三档灰。
.chat-conversation-actions {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2);

  &__note {
    margin: 0;
    font-size: var(--fs-12);
    color: var(--ink-3);
    text-align: center;
  }
}
</style>