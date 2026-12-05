<script setup lang="ts">
// 空态插画（纯内联 SVG，无外部资源）：收件盘托着一件小事的意象，
// 配一行说明文字。收件箱等主页面使用；次要页面沿用 Vant 的空态。
withDefaults(defineProps<{ text?: string; compact?: boolean }>(), { text: '', compact: false })
</script>

<template>
  <div class="empty-state" :class="{ 'empty-state--compact': compact }">
    <svg class="empty-state__art" viewBox="0 0 120 96" fill="none" aria-hidden="true">
      <rect x="26" y="20" width="68" height="52" rx="10" class="empty-state__panel" />
      <path d="M26 54h16.5c1.9 0 3.4 1.5 3.9 3.3C47.7 62 52 64.5 60 64.5s12.3-2.5 13.6-7.2c.5-1.8 2-3.3 3.9-3.3H94" class="empty-state__tray" />
      <circle cx="88" cy="26" r="5" class="empty-state__dot" />
      <circle cx="34" cy="78" r="3" class="empty-state__dot empty-state__dot--soft" />
      <rect x="40" y="34" width="26" height="4" rx="2" class="empty-state__line" />
      <rect x="40" y="44" width="18" height="4" rx="2" class="empty-state__line empty-state__line--short" />
    </svg>
    <p v-if="text !== ''" class="empty-state__text">{{ text }}</p>
    <slot />
  </div>
</template>

<style lang="scss" scoped>
.empty-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: var(--sp-6) var(--sp-4);

  &__art {
    width: 120px;
    height: 96px;

    .empty-state__panel {
      fill: var(--surface);
      stroke: var(--border-strong);
      stroke-width: 1.5;
    }

    .empty-state__tray {
      fill: none;
      stroke: var(--accent-tint-strong);
      stroke-width: 2;
      stroke-linecap: round;
    }

    .empty-state__dot {
      fill: var(--accent);
      opacity: 0.85;

      &--soft {
        fill: var(--accent-tint-strong);
      }
    }

    .empty-state__line {
      fill: var(--surface-2);
      stroke: var(--border);
      stroke-width: 1;

      &--short {
        opacity: 0.7;
      }
    }
  }

  &__text {
    margin: var(--sp-3) 0 0;
    font-size: var(--fs-13);
    color: var(--ink-3);
    text-align: center;
  }

  &--compact {
    padding: var(--sp-4) var(--sp-4);

    .empty-state__art {
      width: 84px;
      height: 68px;
    }
  }
}
</style>
