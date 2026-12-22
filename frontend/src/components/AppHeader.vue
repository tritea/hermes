<script setup lang="ts">
// 页面头部：标题居左、动作居右、细线底边；back 为 true 时渲染返回箭头
//（点击只发事件，去向由页面决定）。所有二级页统一用这一种头部，替代
// Vant 居中标题的 nav-bar。票 61 起动作区最右默认带全屏按钮（每个用这
// 套头部的页面都有一个入口）；页面另有入口（如桌面对话页侧栏常驻自带
// 一颗）时用 fullscreen=false 关掉，同屏不出现两个。
import { useI18n } from 'vue-i18n'
import ChatFullscreenButton from '@/components/ChatFullscreenButton.vue'

withDefaults(defineProps<{ title: string; back?: boolean; fullscreen?: boolean }>(), { back: false, fullscreen: true })

const emit = defineEmits<{ back: [] }>()

const { t } = useI18n({ useScope: 'global' })
</script>

<template>
  <header class="app-header">
    <div class="app-header__inner">
      <button v-if="back" type="button" class="app-header__back" :aria-label="t('common.back')" data-testid="header-back" @click="emit('back')">
        <van-icon name="arrow-left" />
      </button>
      <!-- 左侧前导动作（票 53：对话页的“列表”按钮，跟在返回键之后）。
           缺省不渲染。 -->
      <slot name="leading" />
      <!-- 票 72：单行省略的标题悬停可见完整文本。 -->
      <h1 class="app-header__title" :title="title">{{ title }}</h1>
      <div class="app-header__actions">
        <slot name="actions" />
        <!-- 全屏入口（票 61）：默认在场，排在页面动作之后（最右）。 -->
        <ChatFullscreenButton v-if="fullscreen" testid="app-fullscreen" />
      </div>
    </div>
  </header>
</template>

<style lang="scss" scoped>
.app-header {
  position: sticky;
  top: 0;
  z-index: 10;
  background: rgba(245, 246, 249, 0.92);
  backdrop-filter: blur(6px);
  border-bottom: 1px solid var(--border);
  // 顶部安全区（viewport-fit=cover）：刘海与状态栏占的那一条由页头自己
  // 让出来，背景照样铺满屏顶，不出现一条露底的缝。
  padding-top: env(safe-area-inset-top, 0px);

  // 内容列对齐：桌面端头部内容与 640px 页面列同宽居中，手机端自然满宽。
  &__inner {
    display: flex;
    align-items: center;
    gap: var(--sp-1);
    min-height: 52px;
    max-width: var(--col-max);
    margin: 0 auto;
    padding: 0 var(--sp-2);
  }

  &__back {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 34px;
    height: 34px;
    border: none;
    border-radius: 50%;
    background: transparent;
    color: var(--ink-2);
    font-size: 18px;
    cursor: pointer;
    transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

    &:active {
      background: var(--accent-tint);
      color: var(--accent);
    }
  }

  &__title {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-17);
    font-weight: 600;
    color: var(--ink-1);
    letter-spacing: 0.01em;
    margin: 0;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  &__actions {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
  }
}
</style>
