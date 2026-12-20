<script setup lang="ts">
// 底部动作面板（remote-agent 票 45，spec 51；票 65 加“看进展”）：点一条
// 对话先弹这里，只给这条对话适用的动作——已知会话给“继续对话”（电脑上
// 仍有同键记录时多一个“复制一份继续”）；只在电脑上有的对话给“看进展”
// （只读跟随，不起进程）、 “接管”与“复制一份继续”。纯展示：动作由侧栏
// 执行（确认弹窗、签名、请求都在调用方）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { SidebarRowView } from '@/components/chatSidebarModel'
import type { FollowTarget } from '@/components/chatViewModel'

const props = withDefaults(
  defineProps<{
    // row 为 null 时面板不渲染。
    row: SidebarRowView | null
    // busy 动作在途：按钮禁用，防重复提交。
    busy: boolean
    // 票 65：看进展目标（目录命中与在线状态）与目标远程助手是否在线。
    followTarget?: FollowTarget
    agentOnline?: boolean
  }>(),
  {
    followTarget: () => ({ state: 'offline', agentId: '', online: false }),
    agentOnline: false,
  },
)

const emit = defineEmits<{ continue: []; takeover: []; fork: []; view: []; close: [] }>()

const { t } = useI18n({ useScope: 'global' })

// showContinue“继续对话”：只对真的有 Hermes 会话行的行成立（票 47：按行
// ID 进入；电脑条目没有行 ID，interactive 也不是“认得”的标记）。
const showContinue = computed(() => props.row !== null && props.row.known !== null)
// showTakeover“接管”/showView“看进展”：电脑条目（只在电脑上有记录、没有
// 可进入的会话行）。
const showTakeover = computed(() => props.row !== null && props.row.onlyComputer)
const showView = computed(() => props.row !== null && props.row.kind === 'computer')
const viewHintID = computed<string | undefined>(() => {
  const target = props.followTarget
  if (target.state === 'offline' || target.state === 'ambiguous' || target.state === 'notAllowed') return 'chat-action-view-hint'
  if (!props.agentOnline) return 'chat-action-view-offline'
  return undefined
})
</script>

<template>
  <div v-if="props.row !== null" class="chat-action" data-testid="chat-action-panel">
    <div class="chat-action__backdrop" aria-hidden="true" @click="emit('close')"></div>
    <section class="chat-action__sheet" role="dialog" aria-modal="true">
      <p class="chat-action__title" data-testid="chat-action-title">{{ props.row.title }}</p>
      <p v-if="props.row.summary !== ''" class="chat-action__summary" data-testid="chat-action-summary">
        {{ props.row.summary }}
      </p>
      <div class="chat-action__buttons">
        <!-- 已知会话：继续进入对话（Hermes 行已有的对话）。 -->
        <button
          v-if="showContinue"
          type="button"
          class="chat-action__button chat-action__button--primary"
          :disabled="props.busy"
          data-testid="chat-action-continue"
          @click="emit('continue')"
        >{{ t('chatSidebar.continueAction') }}</button>
        <!-- 票 65：看进展（只读跟随，不起进程）——电脑条目可用；目录不在
             允许的文件夹或多助手命中不了时禁用并说明，离线仍可点并说明。 -->
        <button
          v-if="showView"
          type="button"
          class="chat-action__button chat-action__button--primary"
          :disabled="props.busy || props.followTarget.state !== 'ready'"
          :aria-describedby="viewHintID"
          data-testid="chat-action-view"
          @click="emit('view')"
        >
          <span>{{ t('chatView.action') }}</span>
          <small class="chat-action__hint">{{ t('chatView.actionHint') }}</small>
        </button>
        <p v-if="showView && props.followTarget.state === 'offline'" id="chat-action-view-hint" class="chat-action__note" data-testid="chat-action-view-hint">
          {{ t('chatView.noAgent') }}
        </p>
        <p v-else-if="showView && props.followTarget.state === 'ambiguous'" id="chat-action-view-hint" class="chat-action__note" data-testid="chat-action-view-hint">
          {{ t('chatView.ambiguous') }}
        </p>
        <p v-else-if="showView && props.followTarget.state === 'notAllowed'" id="chat-action-view-hint" class="chat-action__note" data-testid="chat-action-view-hint">
          {{ t('chatFork.notAllowed') }}
        </p>
        <p v-else-if="showView && !props.agentOnline" id="chat-action-view-offline" class="chat-action__note" data-testid="chat-action-view-offline">
          {{ t('chatView.offlineHint') }}
        </p>
        <!-- 只在电脑上且 Hermes 不认识：接管原对话（原地继续，确认弹窗由
             调用方编排）。 -->
        <button
          v-if="showTakeover"
          type="button"
          class="chat-action__button chat-action__button--primary"
          :disabled="props.busy"
          data-testid="chat-action-takeover"
          @click="emit('takeover')"
        >
          <span>{{ t('chatSidebar.takeoverAction') }}</span>
          <small class="chat-action__hint">{{ t('chatSidebar.takeoverHint') }}</small>
        </button>
        <!-- 复制一份继续：电脑上有记录时可用（已知行也适用）；原对话不动。 -->
        <button
          v-if="props.row.kind === 'computer' || props.row.onComputer"
          type="button"
          class="chat-action__button"
          :disabled="props.busy"
          data-testid="chat-action-fork"
          @click="emit('fork')"
        >
          <span>{{ t('chatSidebar.copyAction') }}</span>
          <small class="chat-action__hint">{{ t('chatSidebar.copyHint') }}</small>
        </button>
        <button type="button" class="chat-action__button chat-action__button--quiet" data-testid="chat-action-close" @click="emit('close')">
          {{ t('chatSidebar.actionClose') }}
        </button>
      </div>
    </section>
  </div>
</template>

<style lang="scss" scoped>
// 底部面板：遮罩 + 贴底圆角卡片，与既有 van-popup bottom 弹层的语言一致。
.chat-action {
  position: fixed;
  inset: 0;
  z-index: 100;
  display: flex;
  flex-direction: column;
  justify-content: flex-end;

  &__backdrop {
    position: absolute;
    inset: 0;
    background: rgba(0, 0, 0, 0.4);
  }

  &__sheet {
    position: relative;
    max-width: 640px;
    width: 100%;
    margin: 0 auto;
    padding: var(--sp-4) var(--sp-4) calc(var(--sp-4) + 8px);
    background: var(--surface);
    border-radius: var(--radius-lg) var(--radius-lg) 0 0;
    box-shadow: var(--shadow-md);
  }

  &__title {
    margin: 0;
    font-size: var(--fs-15);
    font-weight: 600;
    color: var(--ink-1);
    overflow-wrap: anywhere;
  }

  &__summary {
    margin: var(--sp-1) 0 0;
    font-size: var(--fs-12);
    color: var(--ink-3);
    overflow-wrap: anywhere;
  }

  &__buttons {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    margin-top: var(--sp-3);
  }

  &__button {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 2px;
    width: 100%;
    padding: var(--sp-2) var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface);
    color: var(--ink-1);
    font-size: var(--fs-14);
    cursor: pointer;
    transition: border-color var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover:not(:disabled) {
      border-color: var(--accent);
    }

    &:disabled {
      opacity: 0.5;
      cursor: default;
    }

    &--primary {
      border-color: var(--accent);
      color: var(--accent-strong);
      font-weight: 600;
    }

    &--quiet {
      border-color: transparent;
      color: var(--ink-3);
      font-size: var(--fs-13);
    }
  }

  &__hint {
    // 可读性下限（审查⑬）：辅助文字不小于 12px。
    font-size: var(--fs-12);
    font-weight: 400;
    color: var(--ink-3);
  }

  &__note {
    margin: 0;
    font-size: var(--fs-12);
    color: var(--ink-3);
    text-align: center;
    overflow-wrap: anywhere;
  }
}
</style>