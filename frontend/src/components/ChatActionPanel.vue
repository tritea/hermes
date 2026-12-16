<script setup lang="ts">
// 底部动作面板（remote-agent 票 45，spec 决策 51）：点一条对话先弹这里，
// 只给这条对话适用的动作——已知会话给“继续对话”（电脑上仍有同键记录时
// 多一个“复制一份继续”）；只在电脑上有的对话给“接管”与“复制一份继续”。
// 纯展示：动作由侧栏执行（确认弹窗、签名、请求都在调用方）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { SidebarRowView } from '@/components/chatSidebarModel'

const props = defineProps<{
  // row 为 null 时面板不渲染。
  row: SidebarRowView | null
  // busy 动作在途：按钮禁用，防重复提交。
  busy: boolean
}>()

const emit = defineEmits<{ continue: []; takeover: []; fork: []; close: [] }>()

const { t } = useI18n({ useScope: 'global' })

// showContinue“继续对话”：已知行，或 interactive 电脑条目（Hermes 认得、
// 只是不在已知第一页——评审：不该让用户以为要“接管”陌生对话）。
const showContinue = computed(
  () => props.row !== null && (props.row.kind === 'known' || props.row.resumable?.interactive === true),
)
// showTakeover“接管”：只在电脑上、且 Hermes 不认识的对话。
const showTakeover = computed(
  () => props.row !== null && props.row.kind === 'computer' && props.row.resumable?.interactive !== true,
)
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
    font-size: var(--fs-11);
    font-weight: 400;
    color: var(--ink-4);
  }
}
</style>