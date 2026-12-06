<script setup lang="ts">
// 快捷键帮助（票 P2-04）：桌面端才显示的小问号与浮层。只列出实际绑定
// 的键位；同意不在列表里，也没有单键。
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'

const { t } = useI18n({ useScope: 'global' })

const open = ref(false)

interface ShortcutEntry {
  key: string
  labelKey: string
}

const entries: ShortcutEntry[] = [
  { key: 'J', labelKey: 'shortcuts.next' },
  { key: 'K', labelKey: 'shortcuts.previous' },
  { key: 'D', labelKey: 'shortcuts.deny' },
  { key: 'H', labelKey: 'shortcuts.handback' },
  { key: 'E', labelKey: 'shortcuts.focusDeny' },
]
</script>

<template>
  <div class="shortcut-help" data-testid="shortcut-help">
    <button
      type="button"
      class="shortcut-help__trigger"
      :aria-label="t('shortcuts.title')"
      :aria-expanded="open"
      data-testid="shortcut-help-trigger"
      @click="open = !open"
    >
      ?
    </button>
    <div v-if="open" class="shortcut-help__popover" role="dialog" data-testid="shortcut-help-popover">
      <div class="shortcut-help__title">{{ t('shortcuts.title') }}</div>
      <dl class="shortcut-help__list">
        <div v-for="entry in entries" :key="entry.key" class="shortcut-help__row">
          <dt><kbd>{{ entry.key }}</kbd></dt>
          <dd>{{ t(entry.labelKey) }}</dd>
        </div>
        <div class="shortcut-help__row">
          <dt><kbd>?</kbd></dt>
          <dd>{{ t('shortcuts.toggleHelp') }}</dd>
        </div>
      </dl>
      <p class="shortcut-help__hint">{{ t('shortcuts.noAllow') }}</p>
    </div>
  </div>
</template>

<style lang="scss" scoped>
// 桌面端（≥1024px）才展示，窄屏不占位置。
.shortcut-help {
  display: none;
  position: relative;

  @media (min-width: 1024px) {
    display: inline-block;
  }

  &__trigger {
    width: 28px;
    height: 28px;
    border: 1px solid var(--border);
    border-radius: 50%;
    background: var(--surface);
    color: var(--ink-3);
    font-size: var(--fs-14);
    font-weight: 600;
    cursor: pointer;

    &:hover {
      color: var(--accent);
      border-color: var(--accent-tint-strong);
    }
  }

  &__popover {
    position: absolute;
    right: 0;
    top: 36px;
    z-index: 20;
    width: 240px;
    padding: var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface);
    box-shadow: var(--shadow-md);
  }

  &__title {
    font-size: var(--fs-13);
    font-weight: 600;
    color: var(--ink-1);
    margin-bottom: var(--sp-2);
  }

  &__list {
    margin: 0;
  }

  &__row {
    display: flex;
    align-items: center;
    gap: var(--sp-3);
    padding: 2px 0;

    dt {
      min-width: 40px;
      margin: 0;
    }

    dd {
      margin: 0;
      font-size: var(--fs-12);
      color: var(--ink-2);
    }

    kbd {
      display: inline-block;
      min-width: 20px;
      padding: 0 5px;
      border: 1px solid var(--border-strong);
      border-radius: 4px;
      background: var(--surface-2);
      font-family: var(--font-mono);
      font-size: var(--fs-11);
      line-height: 18px;
      text-align: center;
      color: var(--ink-1);
    }
  }

  &__hint {
    margin: var(--sp-2) 0 0;
    font-size: var(--fs-11);
    line-height: 1.5;
    color: var(--ink-4);
  }
}
</style>