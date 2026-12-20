<script setup lang="ts">
// 侧栏第二层的“⋯”菜单（票 55 从 ChatSidebar 的模板抽出；票 68 规划 §3 C2
// 第 4 步）：在线助手才渲染；按钮带 aria-haspopup/expanded，菜单里只有
// “停止全部远程对话”一项（点里面不收起、点外面或 Esc 收起由
// useChatSidebarMenu 管）。纯展示：点击上抛 stopAll；父组件通过 ref 调
// close 收起。
import { useI18n } from 'vue-i18n'
import { useChatSidebarMenu } from '@/components/useChatSidebarMenu'

const props = defineProps<{
  // online 助手是否在线：离线时“停止全部”没有意义——整个按钮不渲染。
  online: boolean
  // busy 停止全部请求在途：菜单项禁用防重复。
  busy: boolean
}>()

const emit = defineEmits<{ stopAll: [] }>()

const { t } = useI18n({ useScope: 'global' })
const { menuOpen, menuWrapRef, close, toggle } = useChatSidebarMenu()

function onStopAll(): void {
  close()
  emit('stopAll')
}

defineExpose({ close })
</script>

<template>
  <div v-if="props.online" ref="menuWrapRef" class="chat-sidebar-menu__wrap">
    <button
      type="button"
      class="chat-sidebar-menu__trigger"
      :aria-label="t('chatSidebar.more')"
      :title="t('chatSidebar.more')"
      aria-haspopup="menu"
      :aria-expanded="menuOpen ? 'true' : 'false'"
      data-testid="chat-agent-menu"
      @click="toggle"
    >
      <!-- 内联 SVG“⋯”（票 55：不引入图标库）。 -->
      <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
        <circle cx="3.2" cy="8" r="1.4" />
        <circle cx="8" cy="8" r="1.4" />
        <circle cx="12.8" cy="8" r="1.4" />
      </svg>
    </button>
    <div v-if="menuOpen" class="chat-sidebar-menu__list" role="menu">
      <button
        type="button"
        class="chat-sidebar-menu__item"
        :disabled="props.busy"
        role="menuitem"
        data-testid="chat-stop-all"
        @click="onStopAll"
      >{{ t('agentPanel.stopAll') }}</button>
    </div>
  </div>
</template>

<style lang="scss" scoped>
// “⋯”菜单（票 55）：右对齐的小浮层，一项“停止全部远程对话”。触发器与
// 侧栏图标钮同族（圆形、32px、透明点击扩展区到触屏目标尺寸）。
.chat-sidebar-menu {
  &__wrap {
    position: relative;
    flex: none;
  }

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
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:hover:not(:disabled) {
      background: var(--danger-tint);
      color: var(--danger);
    }

    &:disabled {
      opacity: 0.5;
      cursor: default;
    }
  }
}
</style>