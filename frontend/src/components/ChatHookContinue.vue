<script setup lang="ts">
// 本机记录只读详情的接管入口（从 ChatWorkspaceView 拆出的渲染块；票 48 A
// 语义随迁，票 51/50 补丁保留）：一句只读说明 + 一句审批说明 +
// “在电脑上继续”（走接管：确认 → 签名/配对检查 → 原地续开）。目标助手
// 选不到（离线/多助手无法命中/目录不在允许范围）时禁用并说明，点击前就
// 说清楚，不等 409。票 65 加上“看进展”（只读跟随，不起进程）：variants
// hook=本机对话页，view=只读跟随行页（说明换成跟随页文案）；“看进展”在
// “在电脑上继续”上面。纯展示：接管与跟随流程在 ChatWorkspaceView。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { FollowTarget } from '@/components/chatViewModel'
import type { ForkTarget } from '@/components/chatWorkspaceModel'

const props = withDefaults(
  defineProps<{
    target: ForkTarget
    busy: boolean
    follow: FollowTarget
    following?: boolean
    variant?: 'hook' | 'view'
  }>(),
  {
    following: false,
    variant: 'hook',
  },
)

const emit = defineEmits<{ continue: []; view: [] }>()

const { t } = useI18n({ useScope: 'global' })

// 禁用/离线按钮的说明经 aria-describedby 与按钮关联（只读跟随页不承诺审批）。
const viewHintID = computed<string | undefined>(() => {
  const follow = props.follow
  if (follow.state === 'offline' || follow.state === 'ambiguous' || follow.state === 'notAllowed') return 'hook-view-hint'
  if (!follow.online) return 'hook-view-offline'
  return undefined
})
const continueHintID = computed<string | undefined>(() =>
  props.target.state === 'ready' ? undefined : 'hook-continue-hint',
)
</script>

<template>
  <div class="chat-hook-continue" data-testid="hook-readonly">
    <p class="chat-hook-continue__note">
      {{ t(props.variant === 'view' ? 'chatView.viewNote' : 'sessions.hookReadOnlyNote') }}
    </p>
    <!-- 票 51：审批在只读模式里保留——告诉用户这里能同意/拒绝。票 65：
         只读跟随页（电脑条目）没有本机行、取不到审批卡，不承诺审批。 -->
    <p v-if="props.variant !== 'view'" class="chat-hook-continue__note">
      {{ t('sessions.hookApprovalNote') }}
    </p>
    <!-- 票 65：看进展（只读跟随，不起进程）在上；在电脑上继续（接管）在下。 -->
    <van-button
      size="small"
      type="primary"
      :loading="props.following"
      :disabled="props.busy || props.following || props.follow.state !== 'ready'"
      :aria-describedby="viewHintID"
      data-testid="hook-view"
      @click="emit('view')"
    >{{ t('chatView.action') }}</van-button>
    <p v-if="props.follow.state === 'offline'" id="hook-view-hint" class="chat-hook-continue__hint" data-testid="hook-view-hint">
      {{ t('chatView.noAgent') }}
    </p>
    <p v-else-if="props.follow.state === 'ambiguous'" id="hook-view-hint" class="chat-hook-continue__hint" data-testid="hook-view-hint">
      {{ t('chatView.ambiguous') }}
    </p>
    <p v-else-if="props.follow.state === 'notAllowed'" id="hook-view-hint" class="chat-hook-continue__hint" data-testid="hook-view-hint">
      {{ t('chatFork.notAllowed') }}
    </p>
    <p v-else-if="!props.follow.online" id="hook-view-offline" class="chat-hook-continue__hint" data-testid="hook-view-offline">
      {{ t('chatView.offlineHint') }}
    </p>
    <van-button
      size="small"
      type="primary"
      :loading="props.busy"
      :disabled="props.busy || props.target.state !== 'ready'"
      :aria-describedby="continueHintID"
      data-testid="hook-continue"
      @click="emit('continue')"
    >{{ t('sessions.hookContinueOnComputer') }}</van-button>
    <!-- 目标选不到的说明（票 48 A / 票 50）：离线 / 多助手命中不了 / 目录
         不在允许范围，各自一句白话。 -->
    <p v-if="props.target.state === 'offline'" id="hook-continue-hint" class="chat-hook-continue__hint" data-testid="hook-continue-hint">
      {{ t('chatFork.offline') }}
    </p>
    <p v-else-if="props.target.state === 'ambiguous'" id="hook-continue-hint" class="chat-hook-continue__hint" data-testid="hook-continue-hint">
      {{ t('chatFork.ambiguous') }}
    </p>
    <p v-else-if="props.target.state === 'notAllowed'" id="hook-continue-hint" class="chat-hook-continue__hint" data-testid="hook-continue-hint">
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