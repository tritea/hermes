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
      <span class="collapse-block__action">
        {{ open ? t('request.collapse') : t('request.expand') }}
        <van-icon :name="open ? 'arrow-up' : 'arrow-down'" />
      </span>
    </button>
    <div v-show="open" class="collapse-block__body">
      <slot />
    </div>
  </section>
</template>

<style lang="scss" scoped>
.collapse-block {
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  margin: var(--sp-2) 0;
  overflow: hidden;
  background: var(--surface);

  &__head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    width: 100%;
    padding: 10px 12px;
    background: var(--surface);
    border: none;
    font-size: var(--fs-13);
    cursor: pointer;
    transition: background var(--dur) var(--ease);

    &:active {
      background: var(--surface-2);
    }
  }

  &__title {
    color: var(--ink-1);
    font-weight: 600;
  }

  &__action {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    color: var(--accent);
    font-size: var(--fs-12);
  }

  &__body {
    padding: var(--sp-2) var(--sp-3);
    border-top: 1px solid var(--border);
    background: var(--surface-2);
  }
}
</style>
