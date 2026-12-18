<script setup lang="ts">
// 对话页统一的空态（票 55，spec 决策 65）：图标 + 一句话 + 一个按钮。
// 三处使用：没有远程助手（按钮去接入码页）、这台电脑还没有对话（按钮
// 新对话）、桌面没选对话（只有一句轻提示，不给按钮）。纯展示：文案与
// 动作由调用方给（默认插槽放按钮）。
withDefaults(defineProps<{ text?: string }>(), { text: '' })
</script>

<template>
  <div class="chat-empty-hint">
    <!-- 内联 SVG（票 55：不引入图标库）：一支安静的对话气泡，三种空态共用。 -->
    <svg
      class="chat-empty-hint__icon"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="1.4"
      stroke-linecap="round"
      stroke-linejoin="round"
      aria-hidden="true"
    >
      <path d="M20.4 11.6c0 3.7-3.8 6.7-8.4 6.7-.9 0-1.7-.1-2.5-.3l-4.5 1.5 1.2-3.3c-1.2-1.2-1.9-2.8-1.9-4.6 0-3.7 3.8-6.7 8.4-6.7s7.7 3 7.7 6.7z" />
    </svg>
    <p v-if="text !== ''" class="chat-empty-hint__text">{{ text }}</p>
    <slot />
  </div>
</template>

<style lang="scss" scoped>
// 安静的居中空态：图标用第三档灰（可读性底线，票 55），一句话 13px，
// 按钮（默认插槽）跟在下面。
.chat-empty-hint {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-6) var(--sp-4);
  text-align: center;

  &__icon {
    width: 36px;
    height: 36px;
    color: var(--ink-3);
    opacity: 0.9;
  }

  &__text {
    margin: 0;
    font-size: var(--fs-13);
    color: var(--ink-3);
    overflow-wrap: anywhere;
  }
}
</style>
