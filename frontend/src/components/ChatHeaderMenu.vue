<script setup lang="ts">
// 页头“⋯”菜单（票 73 统一输入）：把原输入框下方的辅助动作挪到页头——
// 网页上在跑时“在电脑上继续”，可续开时“复制一份继续”。开合/点外收起/
// Esc 复用 useChatSidebarMenu；无可用项整个按钮不渲染，点击菜单项即收起。
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useChatSidebarMenu } from '@/components/useChatSidebarMenu'

const props = withDefaults(
  defineProps<{
    canContinueComputer?: boolean
    canFork?: boolean
    busy?: boolean
  }>(),
  { canContinueComputer: false, canFork: false, busy: false },
)

const emit = defineEmits<{ continueComputer: []; fork: [] }>()

const { t } = useI18n({ useScope: 'global' })
const { menuOpen, menuWrapRef, close, toggle } = useChatSidebarMenu()

const hasItems = computed(() => props.canContinueComputer || props.canFork)

// 可用项全部消失时收起浮层（如切换对话后状态变了）。
watch(hasItems, (available) => {
  if (!available) close()
})

function onContinueComputer(): void {
  close()
  emit('continueComputer')
}

function onFork(): void {
  close()
  emit('fork')
}

defineExpose({ close })
</script>

<template>
  <div v-if="hasItems" ref="menuWrapRef" class="chat-header-menu">
    <button
      type="button"
      class="chat-header-menu__trigger"
      :aria-label="t('chatSidebar.more')"
      :title="t('chatSidebar.more')"
      aria-haspopup="menu"
      :aria-expanded="menuOpen ? 'true' : 'false'"
      data-testid="chat-header-menu"
      @click="toggle"
    >
      <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
        <circle cx="3.2" cy="8" r="1.4" />
        <circle cx="8" cy="8" r="1.4" />
        <circle cx="12.8" cy="8" r="1.4" />
      </svg>
    </button>
    <div v-if="menuOpen" class="chat-header-menu__list" role="menu">
      <button
        v-if="props.canContinueComputer"
        type="button"
        class="chat-header-menu__item"
        :disabled="props.busy"
        role="menuitem"
        data-testid="menu-continue-computer"
        @click="onContinueComputer"
      >
        {{ t('chatConversation.continueOnComputer') }}
      </button>
      <button
        v-if="props.canFork"
        type="button"
        class="chat-header-menu__item"
        :disabled="props.busy"
        role="menuitem"
        data-testid="menu-fork"
        @click="onFork"
      >
        {{ t('chatConversation.fork') }}
      </button>
    </div>
  </div>
</template>

<style lang="scss" scoped>
// 页头“⋯”菜单：与侧栏菜单同族的圆形触发钮 + 右对齐小浮层；可读性底线
// 不浅于第三档灰。
.chat-header-menu {
  position: relative;
  flex: none;

  &__trigger {
    position: relative;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    height: 32px;
    flex: none;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-2);
    font-size: 17px;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &::before {
      content: '';
      position: absolute;
      inset: -8px;
    }

    &:hover {
      background: var(--surface-2);
      color: var(--ink-1);
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
    }
  }

  &__list {
    position: absolute;
    right: 0;
    top: calc(100% + 4px);
    z-index: 30;
    min-width: 168px;
    padding: var(--sp-1);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    box-shadow: var(--shadow-md);
  }

  &__item {
    display: block;
    width: 100%;
    border: none;
    background: transparent;
    border-radius: var(--radius-sm);
    padding: 8px var(--sp-2);
    font-size: var(--fs-13);
    color: var(--ink-2);
    text-align: left;
    white-space: nowrap;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover:not(:disabled) {
      background: var(--surface-2);
      color: var(--ink-1);
    }

    &:disabled {
      opacity: 0.5;
      cursor: default;
    }
  }
}
</style>
