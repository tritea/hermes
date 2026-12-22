<script setup lang="ts">
// 会话标签（票 04，spec 4.1）：展示名 + 短标识 + 子代理标记的紧凑形态，
// 组头与提醒行共用。本组件只负责展示，不响应点击——可点性由外层决定
//（组头整块可点；提醒行点行走提醒详情）。名字与短标识都空视为会话行
// 已被清理（spec 9），整块降级为 inbox.sessionGone。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = withDefaults(
  defineProps<{
    // name 会话展示名（title 优先）；shortKey 短标识（末 4 位）。
    name?: string
    shortKey?: string
    subAgent?: boolean
    // testid 子代理标记的 data-testid：组头契约要用（inbox-group-subagent），
    // 提醒行的紧凑标签不传。名字取单词形式，kebab 写法才与 camelCase
    // prop 对得上（“testid”没有连字符，camelize 不会变形）。
    testid?: string
  }>(),
  { name: '', shortKey: '', subAgent: false, testid: undefined },
)

const { t } = useI18n({ useScope: 'global' })

// gone：没有任何可辨认的名字（会话行已被到期清理）。
const gone = computed(() => props.name === '' && props.shortKey === '')
</script>

<template>
  <span class="session-chip" :class="{ 'session-chip--gone': gone }">
    <template v-if="!gone">
      <!-- 票 72：名字单行省略，悬停 title 给完整文本。 -->
      <span class="session-chip__name" :title="props.name">{{ props.name }}</span>
      <span v-if="props.shortKey !== ''" class="session-chip__key tabular">{{ props.shortKey }}</span>
      <span v-if="props.subAgent" class="session-chip__sub" :data-testid="props.testid">
        {{ t('inbox.subAgent') }}
      </span>
    </template>
    <template v-else>{{ t('inbox.sessionGone') }}</template>
  </span>
</template>

<style lang="scss" scoped>
.session-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  min-width: 0;
  max-width: 100%;

  &__name {
    min-width: 0;
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__key {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-family: var(--font-mono);
    background: var(--surface-2);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  &__sub {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--warning);
    background: var(--warning-tint);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  // 已清理：只剩一句降级文案，弱化显示。
  &--gone {
    font-size: var(--fs-12);
    color: var(--ink-4);
  }
}
</style>
