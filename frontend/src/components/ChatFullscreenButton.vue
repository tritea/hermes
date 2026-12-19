<script setup lang="ts">
// 全屏切换按钮（票 61 起全局共用的入口：对话页/侧栏两级头部、共用页头、
// 收件箱头部都是这一颗）。与旧版的两点不同：
// 1. 不再按环境隐藏——旧版 v-if="supported" 让 iOS Safari 等整个不见，
//    用户找不到入口；现在按钮照常渲染，点击时环境不支持给一句白话说明
//    （换 Chrome 打开，或添加到主屏幕），不抛错、不静默。
// 2. 图标是内联 SVG——Vant 4.10.2 的图标字体里没有 fullscreen 字形，
//    van-icon 渲染成 32×32 的透明空白（与侧栏“⋯”同一画法：currentColor、
//    aria-hidden，不引入图标库）。全屏中换成“收拢”字形（四支箭头指向
//    中心），aria-pressed/aria-label/title 同步换词。
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { useFullscreen } from '@/composables/useFullscreen'
import { isFullscreenSupported } from '@/utils/fullscreen'

defineProps<{
  // testid 各处的 data-testid（侧栏第一层/第二层/页头各一个契约名）。
  testid: string
}>()

const { t } = useI18n({ useScope: 'global' })
const { active, toggle } = useFullscreen()

// press 点击处理：支持与不支持在这里分岔。能力判定用 utils 的
// isFullscreenSupported 现读 document（不在挂载期缓存）——能力变化点击
// 即生效；不支持时只弹说明，不请求全屏。
function press(): void {
  if (!isFullscreenSupported()) {
    showToast(t('chatFullscreen.unsupported'))
    return
  }
  void toggle()
}
</script>

<template>
  <button
    type="button"
    class="chat-fullscreen"
    :aria-pressed="active ? 'true' : 'false'"
    :aria-label="active ? t('chatSidebar.exitFullscreen') : t('chatSidebar.fullscreen')"
    :title="active ? t('chatSidebar.exitFullscreen') : t('chatSidebar.fullscreen')"
    :data-testid="testid"
    @click="press"
  >
    <!-- 进入全屏：四角括号（expand）。 -->
    <svg v-if="!active" class="chat-fullscreen__icon" width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
      <path d="M2 2h5v1.8H3.8V7H2z" />
      <path d="M14 2v5h-1.8V3.8H9V2z" />
      <path d="M14 14H9v-1.8h3.2V9H14z" />
      <path d="M2 14V9h1.8v3.2H7V14z" />
    </svg>
    <!-- 全屏中：四支箭头指向中心（收拢，读作“退出全屏”）。 -->
    <svg v-else class="chat-fullscreen__icon chat-fullscreen__icon--exit" width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
      <path d="M7 8 2.8 4.8v6.4z" />
      <path d="M9 8l4.2-3.2v6.4z" />
      <path d="M8 7 4.8 2.8h6.4z" />
      <path d="M8 9l-3.2 4.2h6.4z" />
    </svg>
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

.chat-fullscreen__icon {
  display: block;
}
</style>
