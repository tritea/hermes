<script setup lang="ts">
// 工作台左栏的会话列表（remote-agent 票 08，spec 4.4）：行内给展示名、
// 短标识、状态徽标、相对时间与“远程”chip，当前会话高亮。本组件只展示
// 与上报选择，数据与导航都由工作台视图负责；展示名/状态/远程判定复用
// chatWorkspaceModel 纯函数，相对时间复用 formatRelative（超过 24 小时
// 回退绝对时间，悬停标题保留完整时刻）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { SessionSummary } from '@/api/schema'
import { formatDate } from '@/utils/format'
import { isRemoteSession, relativeLabel, sessionDisplayName, stateLabelKey } from '@/components/chatWorkspaceModel'

const props = defineProps<{ sessions: SessionSummary[]; currentID: string }>()

const emit = defineEmits<{ select: [id: string] }>()

const { t } = useI18n({ useScope: 'global' })

// RowView 是行的展示视图：把判定与文案拼好留给模板，模板只做渲染。
interface RowView {
  id: string
  name: string
  shortKey: string
  remote: boolean
  stateKey: string | null
  state: string
  time: string
  timeTitle: string
}

// rows 全部新对象：输入数组不被改动（不可变约定）。
const rows = computed<RowView[]>(() =>
  props.sessions.map((session) => ({
    id: session.id,
    name: sessionDisplayName(session),
    shortKey: session.short_key,
    remote: isRemoteSession(session),
    stateKey: stateLabelKey(session.state),
    state: session.state ?? 'idle',
    time:
      session.last_event_at !== undefined && session.last_event_at !== null
        ? relativeLabel(session.last_event_at, new Date(), t)
        : '',
    timeTitle:
      session.last_event_at !== undefined && session.last_event_at !== null
        ? formatDate(session.last_event_at)
        : '',
  })),
)
</script>

<template>
  <div class="chat-session-list" data-testid="chat-session-list">
    <button
      v-for="row in rows"
      :key="row.id"
      type="button"
      class="chat-session-list__row"
      :class="{ 'chat-session-list__row--active': row.id === currentID }"
      :data-active="row.id === currentID ? 'true' : 'false'"
      data-testid="chat-session-item"
      :data-session-id="row.id"
      @click="emit('select', row.id)"
    >
      <span class="chat-session-list__head">
        <span class="chat-session-list__name">{{ row.name }}</span>
        <span v-if="row.shortKey !== ''" class="chat-session-list__key tabular" data-testid="chat-session-key">{{ row.shortKey }}</span>
        <span v-if="row.remote" class="chat-session-list__remote" data-testid="chat-session-remote">{{ t('sessions.remoteSource') }}</span>
      </span>
      <span class="chat-session-list__meta">
        <span
          v-if="row.stateKey !== null"
          class="chat-session-list__state"
          :class="`chat-session-list__state--${row.state}`"
          data-testid="chat-session-state"
        >{{ t(row.stateKey) }}</span>
        <span v-if="row.time !== ''" class="chat-session-list__time tabular" data-testid="chat-session-time" :title="row.timeTitle">
          {{ row.time }}
        </span>
      </span>
    </button>
  </div>
</template>

<style lang="scss" scoped>
.chat-session-list {
  display: flex;
  flex-direction: column;
  gap: var(--sp-2);
  min-height: 0;

  &__row {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    width: 100%;
    padding: var(--sp-2) var(--sp-3);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
    background: var(--surface);
    box-shadow: var(--shadow-xs);
    text-align: left;
    cursor: pointer;
    transition: border-color var(--dur) var(--ease), background var(--dur) var(--ease);

    // 当前会话高亮：强调色描边 + 浅底，一眼可辨正在聊的是谁。
    &--active {
      border-color: var(--accent);
      background: var(--accent-tint);
    }
  }

  &__head {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__name {
    flex: 1;
    min-width: 0;
    font-size: var(--fs-14);
    font-weight: 600;
    color: var(--ink-1);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // 短标识与“远程”chip：与 /sessions 列表行同一徽标形态。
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

  &__remote {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--accent-strong);
    background: var(--accent-tint);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  &__meta {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-2);
    min-width: 0;
  }

  &__state {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    border-radius: 6px;
    padding: 1px 7px;
    background: var(--surface-2);
    color: var(--ink-3);

    &--running {
      background: var(--accent-tint);
      color: var(--accent-strong);
    }

    &--waiting {
      background: var(--warning-tint);
      color: var(--warning);
    }

    &--ended {
      background: transparent;
      color: var(--ink-4);
    }
  }

  &__time {
    min-width: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
}
</style>
