<script setup lang="ts">
// 全屏切换按钮（对话页头部与侧栏两级头部共用一个组件，三处按钮天然同
// 拍）：只支持 Fullscreen API 的环境渲染——iOS Safari 等不摆一个点了没
// 反应的控件。状态与切换都来自 useFullscreen；全屏中图标转 180°（同一
// 个字形读作“退出”），aria-pressed/aria-label/title 同步换词。
import { useI18n } from 'vue-i18n'
import { useFullscreen } from '@/composables/useFullscreen'

defineProps<{
  // testid 各处的 data-testid（侧栏第一层/第二层/对话页头部各一个契约名）。
  testid: string
}>()

const { t } = useI18n({ useScope: 'global' })
const { supported, active, toggle } = useFullscreen()
</script>

<template>
  <button
    v-if="supported"
    type="button"
    class="chat-fullscreen"
    :aria-pressed="active ? 'true' : 'false'"
    :aria-label="active ? t('chatSidebar.exitFullscreen') : t('chatSidebar.fullscreen')"
    :title="active ? t('chatSidebar.exitFullscreen') : t('chatSidebar.fullscreen')"
    :data-testid="testid"
    @click="toggle"
  >
    <van-icon name="fullscreen" :class="{ 'chat-fullscreen__icon--exit': active }" />
  </button>
</template>

<style lang="scss" scoped>
// 圆形图标钮：与 AppHeader 返回键、chat-sidebar__icon 同族（透明底、
// hover 浅底、焦点环），透明点击扩展区扩到触屏目标尺寸（审查⑧口径）。
.chat-fullscreen {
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

  :deep(.van-icon) {
    display: block;
    transition: transform var(--dur) var(--ease);
  }
}

// 全屏中转 180°：同一个 fullscreen 字形读作“退出全屏”。
.chat-fullscreen__icon--exit {
  transform: rotate(180deg);
}
</style>
