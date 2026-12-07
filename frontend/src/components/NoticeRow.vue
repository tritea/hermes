<script setup lang="ts">
// 提醒行（票 04 从 InboxView 搬出并加会话标签）：未读点、按 kind 分派
// 的图标与文案（notices/view 同一套映射）、“等待已结束”标签、会话标签
// （inbox-notice-session，紧凑 SessionChip）。点击只上报 open：标已读与
// 跳提醒详情由收件箱统一处理，行为与票 01 一致。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import SessionChip from '@/components/SessionChip.vue'
import { noticeViewOf } from '@/notices/view'
import type { NoticesEntry } from '@/stores/notices'

const props = defineProps<{ item: NoticesEntry }>()
const emit = defineEmits<{ open: [] }>()
const { t } = useI18n({ useScope: 'global' })

const view = computed(() => noticeViewOf(props.item, t))

// chip 是会话标签的展示参数：无 session 块（旧服务端载荷）或 exists=false
// （会话行已被到期清理，spec 9）时两个名字都给空串，SessionChip 据此
// 降级为“会话已清理”——没有可去的会话，标签本身不可点。
const chip = computed<{ name: string; shortKey: string; subAgent: boolean }>(() => {
  const block = props.item.session
  if (block === null || !block.exists) return { name: '', shortKey: '', subAgent: false }
  return { name: block.display_name, shortKey: block.short_key, subAgent: block.sub_agent }
})
</script>

<template>
  <button
    type="button"
    class="inbox-notice"
    :class="{ 'inbox-notice--unread': props.item.readAt === null }"
    data-testid="inbox-notice"
    @click="emit('open')"
  >
    <span v-if="view.icon !== ''" class="inbox-notice__icon" :class="`inbox-notice__icon--${view.tone}`">
      <van-icon :name="view.icon" />
    </span>
    <span v-else class="inbox-notice__dot" />
    <span class="inbox-notice__main">
      <span class="inbox-notice__title" :class="{ 'inbox-notice__title--failed': view.tone === 'failed' }">{{ view.title }}</span>
      <span class="inbox-notice__tags">
        <span v-if="props.item.holdEndedAt" class="inbox-notice__tag" data-testid="inbox-notice-hold-ended">
          {{ t('inbox.holdEnded') }}
        </span>
        <SessionChip
          class="inbox-notice__session"
          data-testid="inbox-notice-session"
          :name="chip.name"
          :short-key="chip.shortKey"
          :sub-agent="chip.subAgent"
        />
      </span>
      <span v-if="view.body !== ''" class="inbox-notice__body">{{ view.body }}</span>
    </span>
    <van-icon name="arrow" class="inbox-notice__chev" />
  </button>
</template>

<style lang="scss" scoped>
.inbox-notice {
  display: flex;
  align-items: flex-start;
  gap: var(--sp-2);
  width: 100%;
  padding: 11px var(--sp-4);
  border: none;
  border-bottom: 1px solid var(--border);
  background: var(--surface);
  text-align: left;
  cursor: pointer;
  transition: background var(--dur) var(--ease);

  &:last-child {
    border-bottom: none;
  }

  &:active {
    background: var(--surface-2);
  }

  &__dot {
    flex-shrink: 0;
    width: 6px;
    height: 6px;
    margin-top: 7px;
    border-radius: 50%;
    background: var(--border-strong);
  }

  &--unread &__dot {
    background: var(--accent);
  }

  // kind 图标（票 P2-02）：异常结束红色、本机确认琥珀色。
  &__icon {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    margin-top: 1px;
    border-radius: 50%;
    font-size: 13px;

    .van-icon {
      line-height: 1;
    }

    &--failed {
      background: var(--danger-tint, rgba(220, 38, 38, 0.12));
      color: var(--danger, #dc2626);
    }

    &--prompt {
      background: var(--warning-tint);
      color: var(--warning);
    }
  }

  &__main {
    flex: 1;
    min-width: 0;
  }

  &__title {
    display: block;
    font-size: var(--fs-14);
    font-weight: 500;
    color: var(--ink-1);
    line-height: 1.45;
  }

  &--unread &__title {
    font-weight: 600;
  }

  &__title--failed {
    color: var(--danger, #dc2626);
  }

  // 标签行：“等待已结束”与会话标签同排，放得下就并排，放不下换行。
  &__tags {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px;
    margin-top: 3px;
  }

  &__tag {
    display: inline-block;
    padding: 0 6px;
    border-radius: 4px;
    background: var(--surface-2);
    color: var(--ink-4);
    font-size: var(--fs-11);
    line-height: 18px;
  }

  // 会话标签走紧凑版：行内比组头小一号。
  &__session :deep(.session-chip__name) {
    font-size: var(--fs-12);
  }

  &__body {
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
    font-size: var(--fs-12);
    color: var(--ink-3);
    margin-top: 2px;
    line-height: 1.5;
  }

  &__chev {
    flex-shrink: 0;
    color: var(--ink-4);
    font-size: 14px;
    margin-top: 3px;
  }
}
</style>
