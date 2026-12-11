<script setup lang="ts">
// 工作台左栏的会话列表（remote-agent 票 08，spec 4.4）：标题行给展示名与
// “远程”chip，副行给状态徽标与“短标识 · 相对时间”（ui 评审修复 3：短
// 标识挪到副行与时间并列，行内要素一眼可辨）。本组件只展示与上报选择，
// 数据与导航都由工作台视图负责；展示名/状态/远程/活动时间取值复用
// chatWorkspaceModel 纯函数，相对时间复用 formatRelative（超过 24 小时
// 回退绝对时间，悬停标题保留完整时刻）。
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { SessionSummary } from '@/api/schema'
import { formatDate } from '@/utils/format'
import { isRemoteSession, relativeLabel, sessionActivityISO, sessionDisplayName, stateLabelKey } from '@/components/chatWorkspaceModel'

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
  props.sessions.map((session) => {
    // 活动时间（ui 评审修复 3）：last_event_at 优先、created_at 兜底（远程
    // 链路的服务端目前不回填 last_event_at）；都缺为空串，不渲染时间。
    const activityISO = sessionActivityISO(session)
    return {
      id: session.id,
      name: sessionDisplayName(session),
      shortKey: session.short_key,
      remote: isRemoteSession(session),
      stateKey: stateLabelKey(session.state),
      state: session.state ?? 'idle',
      time: activityISO === '' ? '' : relativeLabel(activityISO, new Date(), t),
      timeTitle: activityISO === '' ? '' : formatDate(activityISO),
    }
  }),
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
        <span v-if="row.remote" class="chat-session-list__remote" data-testid="chat-session-remote">{{ t('sessions.remoteSource') }}</span>
      </span>
      <span class="chat-session-list__meta">
        <span
          v-if="row.stateKey !== null"
          class="chat-session-list__state"
          :class="`chat-session-list__state--${row.state}`"
          data-testid="chat-session-state"
        >{{ t(row.stateKey) }}</span>
        <!-- 副行时间戳（ui 评审修复 3）：短标识 · 相对时间；只缺短标识只
             给时间，只缺时间只给短标识，分隔点不落单。悬停给完整时刻。 -->
        <span
          v-if="row.shortKey !== '' || row.time !== ''"
          class="chat-session-list__stamp"
          data-testid="chat-session-stamp"
          :title="row.timeTitle"
        >
          <span v-if="row.shortKey !== ''" class="chat-session-list__key tabular" data-testid="chat-session-key">{{ row.shortKey }}</span>
          <span v-if="row.shortKey !== '' && row.time !== ''" class="chat-session-list__dot">·</span>
          <span v-if="row.time !== ''" class="chat-session-list__time tabular" data-testid="chat-session-time">
            {{ row.time }}
          </span>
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

  // 短标识（副行时间戳内）与“远程”chip（标题行）：与 /sessions 列表行
  // 同一徽标形态。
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

  // 副行时间戳（ui 评审修复 3）：“短标识 · 相对时间”靠右成组，窄行下
  // 整组截断不散架。
  &__stamp {
    display: inline-flex;
    align-items: baseline;
    gap: 5px;
    min-width: 0;
  }

  &__dot {
    flex-shrink: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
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
