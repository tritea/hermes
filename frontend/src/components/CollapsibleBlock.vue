<script setup lang="ts">
// 可折叠内容块：完整内容默认可展开/收起，不截断（system-design 第 7 节
// “工具输入用等宽字体、纯文本、可折叠地完整显示，不截断”）。
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(
  defineProps<{
    title: string
    defaultOpen?: boolean
  }>(),
  { defaultOpen: false },
)

const { t } = useI18n({ useScope: 'global' })
const open = ref<boolean>(props.defaultOpen)

function toggle(): void {
  open.value = !open.value
}
</script>

<template>
  <section class="collapse-block">
    <button type="button" class="collapse-block__head" :aria-expanded="open" @click="toggle">
      <span class="collapse-block__title">{{ props.title }}</span>
      <span class="collapse-block__action">{{ open ? t('request.collapse') : t('request.expand') }}</span>
    </button>
    <div v-show="open" class="collapse-block__body">
      <slot />
    </div>
  </section>
</template>

<style lang="scss" scoped>
.collapse-block {
  border: 1px solid var(--van-border-color, #ebedf0);
  border-radius: 8px;
  margin: 8px 0;
  overflow: hidden;

  &__head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    width: 100%;
    padding: 8px 12px;
    background: var(--van-background-2, #fff);
    border: none;
    font-size: 13px;
    cursor: pointer;
  }

  &__title {
    color: var(--van-text-color, #323233);
    font-weight: 600;
  }

  &__action {
    color: var(--van-primary-color, #1989fa);
  }

  &__body {
    padding: 8px 12px;
    border-top: 1px solid var(--van-border-color, #ebedf0);
    background: var(--van-background, #f7f8fa);
  }
}
</style>
