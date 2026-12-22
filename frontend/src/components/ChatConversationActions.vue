<script setup lang="ts">
// 票 68：对话页输入框下方的动作区（规划 §3 C3.3）。渲染可用的动作按钮：
// 网页上在跑 → “在电脑上继续”；可续开 → “复制一份继续”（次级）。票 71 B
// 起说明行退场——离线 / 没有可用助手 / 没装 hook 的说明收敛成输入框上方
// 的一行小提示（工作台渲染），没有可用按钮时整块不渲染。纯展示：动作流
// 程在 useChatContinueOnComputer / 工作台。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ConversationDriver } from '@/api/conversationSchema'
import type { ComposerMode } from '@/components/conversationModel'

const props = withDefaults(
  defineProps<{
    mode: ComposerMode
    driver: ConversationDriver
    canFork?: boolean
    busy?: boolean
  }>(),
  { canFork: false, busy: false },
)

const emit = defineEmits<{ continueComputer: []; fork: [] }>()

const { t } = useI18n({ useScope: 'global' })

// hasActions 没有可用按钮就整块退场（票 71 B）：说明行已收敛到输入框上方
// 的小提示，空壳不再占位。
const hasActions = computed(
  () => props.mode !== 'none' && (props.driver === 'web_running' || props.canFork === true),
)
</script>

<template>
  <div v-if="hasActions" class="chat-conversation-actions" data-testid="conversation-actions">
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
  </div>
</template>

<style lang="scss" scoped>
// 动作区：居中收拢的一行按钮，不与消息流抢空间。
.chat-conversation-actions {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-2);
}
</style>
