<script setup lang="ts">
// 本机记录只读详情的接管入口（从 ChatWorkspaceView 拆出的渲染块；票 48 A
// 语义随迁，票 51/50 补丁保留）：一句只读说明 + 一句审批说明 +
// “在电脑上继续”（走接管：确认 → 签名/配对检查 → 原地续开）。目标助手
// 选不到（离线/多助手无法命中/目录不在允许范围）时禁用并说明，点击前就
// 说清楚，不等 409。纯展示：接管流程在 ChatWorkspaceView。
import { useI18n } from 'vue-i18n'
import type { ForkTarget } from '@/components/chatWorkspaceModel'

defineProps<{
  target: ForkTarget
  busy: boolean
}>()

const emit = defineEmits<{ continue: [] }>()

const { t } = useI18n({ useScope: 'global' })
</script>

<template>
  <div class="chat-hook-continue" data-testid="hook-readonly">
    <p class="chat-hook-continue__note">{{ t('sessions.hookReadOnlyNote') }}</p>
    <!-- 票 51：审批在只读模式里保留——告诉用户这里能同意/拒绝。 -->
    <p class="chat-hook-continue__note">{{ t('sessions.hookApprovalNote') }}</p>
    <van-button
      size="small"
      type="primary"
      :loading="busy"
      :disabled="busy || target.state !== 'ready'"
      data-testid="hook-continue"
      @click="emit('continue')"
    >{{ t('sessions.hookContinueOnComputer') }}</van-button>
    <!-- 目标选不到的说明（票 48 A / 票 50）：离线 / 多助手命中不了 / 目录
         不在允许范围，各自一句白话。 -->
    <p v-if="target.state === 'offline'" class="chat-hook-continue__hint" data-testid="hook-continue-hint">
      {{ t('chatFork.offline') }}
    </p>
    <p v-else-if="target.state === 'ambiguous'" class="chat-hook-continue__hint" data-testid="hook-continue-hint">
      {{ t('chatFork.ambiguous') }}
    </p>
    <p v-else-if="target.state === 'notAllowed'" class="chat-hook-continue__hint" data-testid="hook-continue-hint">
      {{ t('chatFork.notAllowed') }}
    </p>
  </div>
</template>

<style lang="scss" scoped>
// 只读说明与接管入口：一行淡字 + 一个动作，居中收拢，不与消息流抢空间
// （面板仍是 flex:1 的主体）。提示行不浅于第三档灰（票 55 可读性底线）。
.chat-hook-continue {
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

  &__hint {
    margin: 0;
    font-size: var(--fs-12);
    color: var(--ink-3);
    text-align: center;
  }
}
</style>
