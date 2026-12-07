<script setup lang="ts">
// 收件箱分组容器（票 04，spec 4.2）：组头是可点的会话标签（展示名、
// 短标识、子代理标记、状态徽标、条数），点进该会话详情；组体先请求卡片
// 后值守卡片——顺序由 inboxGroups 排好，这里不掺排序。J/K 的选中态仍
// 落在请求卡片上（selectedId 比对）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import RequestCard from '@/components/RequestCard.vue'
import SessionChip from '@/components/SessionChip.vue'
import StopPendingCard from '@/components/StopPendingCard.vue'
import type { InboxGroup } from '@/views/inbox/inboxGroups'

const props = withDefaults(defineProps<{ group: InboxGroup; selectedId?: string }>(), { selectedId: '' })
const { t } = useI18n({ useScope: 'global' })
const router = useRouter()

// count 条数 chip：请求与值守卡片都算“这个会话在等的事”。
const count = computed(() => props.group.requests.length + props.group.stopPending.length)

// stateLabel 状态徽标沿用会话页的 sessions.state* 文案；只有值守卡片的
// 组拿不到 state（提醒块不带），词汇外的值也按缺失处理——整块隐藏。
const stateLabel = computed(() => {
  const keys: Record<string, string> = {
    running: 'sessions.stateRunning',
    waiting: 'sessions.stateWaiting',
    idle: 'sessions.stateIdle',
    ended: 'sessions.stateEnded',
  }
  const key = keys[props.group.session.state]
  return key === undefined ? '' : t(key)
})

function open(): void {
  // 会话行已被清理（exists=false）的组头禁用，正常路径不会进来。
  if (!props.group.session.exists) return
  router.push(`/sessions/${props.group.session.id}`)
}
</script>

<template>
  <section class="inbox-group" :data-testid="`inbox-group-${props.group.session.id}`">
    <button
      type="button"
      class="inbox-group__head"
      :data-testid="`inbox-group-header-${props.group.session.id}`"
      :disabled="!props.group.session.exists"
      @click="open"
    >
      <SessionChip
        class="inbox-group__chip"
        :name="props.group.session.displayName"
        :short-key="props.group.session.shortKey"
        :sub-agent="props.group.session.subAgent"
        testid="inbox-group-subagent"
      />
      <span
        v-if="stateLabel !== ''"
        class="inbox-group__state"
        :class="`inbox-group__state--${props.group.session.state}`"
        data-testid="inbox-group-state"
      >
        {{ stateLabel }}
      </span>
      <span class="inbox-group__count tabular" data-testid="inbox-group-count">
        {{ t('inbox.groupCount', { count }) }}
      </span>
      <van-icon v-if="props.group.session.exists" name="arrow" class="inbox-group__chev" />
    </button>
    <div class="inbox-group__body">
      <RequestCard
        v-for="item in props.group.requests"
        :key="item.id"
        :item="item"
        :selected="item.id === props.selectedId"
      />
      <StopPendingCard v-for="item in props.group.stopPending" :key="item.id" :item="item" />
    </div>
  </section>
</template>

<style lang="scss" scoped>
.inbox-group {
  margin-bottom: var(--sp-3);

  &__head {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    width: 100%;
    padding: 6px 2px;
    border: none;
    background: transparent;
    text-align: left;
    cursor: pointer;
    transition: opacity var(--dur) var(--ease);

    &:active {
      opacity: 0.7;
    }

    &:disabled {
      cursor: default;
    }
  }

  // 组头里的会话标签略收紧：给状态徽标与条数让位。
  &__chip {
    flex: 1;
    min-width: 0;

    :deep(.session-chip__name) {
      font-size: var(--fs-13);
    }
  }

  &__state {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    color: var(--ink-3);
    background: var(--surface-2);
    border-radius: 4px;
    padding: 0 6px;
    line-height: 18px;

    // 状态色与会话页同一套语义：等待琥珀、进行中绿。
    &--waiting {
      color: var(--warning);
      background: var(--warning-tint);
    }

    &--running {
      color: var(--success);
      background: var(--success-tint);
    }
  }

  &__count {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    background: var(--surface-2);
    border-radius: 9px;
    padding: 0 8px;
    line-height: 18px;
    font-variant-numeric: tabular-nums;
  }

  &__chev {
    flex-shrink: 0;
    color: var(--ink-4);
    font-size: 13px;
  }

  &__body {
    // 组体没有额外留白：卡片自带外距，视觉与原平铺列表一致。
    min-width: 0;
  }
}
</style>
