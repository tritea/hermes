<script setup lang="ts">
// 侧栏的一行对话（remote-agent 票 45，spec 决策 51）：两行安静结构，沿用
// 票 34 的语言——第一行展示名 + 待处理数点 + 相对时间；第二行状态点+状态词
// · 短编号 · “仅电脑”标记，运行中的行靠右给止损键。纯展示：数据与动作由
// 侧栏提供（open/stop 只上抛）。行根元素用 div role=button（行内要放停止
// 按钮，按钮不能嵌按钮——与既有列表行同一先例）。
import { useI18n } from 'vue-i18n'
import type { SidebarRowView } from '@/components/chatSidebarModel'

const props = defineProps<{
  row: SidebarRowView
  // current 当前打开的会话（已知行才有意义）——高亮用。
  current: boolean
  // stopping 该行的停止请求在途（busy 态）。
  stopping: boolean
  // agentName 助手归属名：仅配置了多个助手时由侧栏传入（单助手部署下列
  // 表已按助手分组在助手条上，逐行重复同名是噪音，票 45 的“多助手时标
  // 助手名”）。
  agentName?: string
}>()

const emit = defineEmits<{ open: []; stop: [] }>()

const { t } = useI18n({ useScope: 'global' })
</script>

<template>
  <div
    role="button"
    tabindex="0"
    class="chat-row"
    :class="{
      'chat-row--active': props.current,
      'chat-row--ended': props.row.state === 'ended',
    }"
    :data-kind="props.row.kind"
    :data-session-id="props.row.id"
    :data-active="props.current ? 'true' : 'false'"
    data-testid="chat-row"
    @click="emit('open')"
    @keydown.enter="emit('open')"
  >
    <span class="chat-row__head">
      <span class="chat-row__name" data-testid="chat-row-name">{{ props.row.title }}</span>
      <span
        v-if="props.row.pending > 0"
        class="chat-row__pending"
        data-testid="chat-row-pending"
        :title="t('sessions.pendingCount', { n: props.row.pending })"
      >{{ props.row.pending }}</span>
      <span
        v-if="props.row.time !== ''"
        class="chat-row__time tabular"
        data-testid="chat-row-time"
        :title="props.row.timeTitle"
      >{{ props.row.time }}</span>
    </span>
    <span class="chat-row__meta">
      <span
        v-if="props.row.stateKey !== null"
        class="chat-row__state"
        :class="`chat-row__state--${props.row.state}`"
        data-testid="chat-row-state"
      ><span class="chat-row__dot" aria-hidden="true"></span>{{ t(props.row.stateKey) }}</span>
      <span v-if="props.row.stateKey !== null && props.row.shortKey !== ''" class="chat-row__sep" aria-hidden="true">·</span>
      <span v-if="props.row.shortKey !== ''" class="chat-row__key tabular">{{ props.row.shortKey }}</span>
      <!-- 助手归属（票 45）：多助手部署才标，单助手不重复。 -->
      <span v-if="(props.agentName ?? '') !== ''" class="chat-row__agent" data-testid="chat-row-agent">
        {{ props.agentName }}
      </span>
      <!-- 仅电脑：只在电脑上有记录、还没被网页接手的对话（点开弹接管/复制）。 -->
      <span v-if="props.row.onlyComputer" class="chat-row__computer" data-testid="chat-row-computer">
        {{ t('chatSidebar.onlyComputer') }}
      </span>
      <!-- 行级停止（票 32 语义随迁）：活动远程行的止损键；stop 阻断冒泡，
           不得触发行导航（键盘 Enter 产生的 click 一并拦住）。 -->
      <button
        v-if="props.row.cancellable"
        type="button"
        class="chat-row__stop"
        :disabled="props.stopping"
        :data-busy="props.stopping ? 'true' : 'false'"
        data-testid="chat-row-stop"
        @click.stop="emit('stop')"
        @keydown.enter.stop
      >{{ t('sessions.rowStop') }}</button>
    </span>
  </div>
</template>

<style lang="scss" scoped>
// 行：与票 34 的行同语言——细边卡片、两行安静结构、当前项强调色描边。
.chat-row {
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

  &--active {
    border-color: var(--accent);
    background: var(--accent-tint);
  }

  &--ended {
    opacity: 0.55;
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

  &__pending {
    flex-shrink: 0;
    min-width: var(--sp-4);
    padding: 0 var(--sp-1);
    border-radius: 999px;
    background: var(--accent);
    color: var(--surface);
    font-size: var(--fs-11);
    font-weight: 600;
    line-height: var(--sp-4);
    text-align: center;
    font-variant-numeric: tabular-nums;
  }

  &__time {
    flex-shrink: 0;
    max-width: 40%;
    font-size: var(--fs-11);
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  &__meta {
    display: flex;
    align-items: baseline;
    gap: var(--sp-1);
    min-width: 0;
  }

  // 状态 = 彩色小圆点 + 词（票 34）：running 强调色、waiting 警示色、
  // idle/ended 灰。
  &__state {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 500;
    color: var(--ink-3);

    &--running {
      color: var(--accent-strong);

      .chat-row__dot {
        background: var(--accent);
        animation: chat-row-dot-breathe 1.6s var(--ease) infinite;
      }
    }

    &--waiting {
      color: var(--warning);

      .chat-row__dot {
        background: var(--warning);
      }
    }

    &--idle,
    &--ended {
      color: var(--ink-4);

      .chat-row__dot {
        background: var(--ink-4);
      }
    }
  }

  &__dot {
    flex-shrink: 0;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--ink-4);
  }

  &__sep {
    flex-shrink: 0;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }

  &__key {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-4);
    font-family: var(--font-mono);
  }

  // 助手归属名（票 45，多助手时）：与短编号同档弱字。
  &__agent {
    flex-shrink: 0;
    max-width: 40%;
    font-size: var(--fs-11);
    color: var(--ink-4);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  // “仅电脑”（票 45）：提醒这是电脑上的记录、还没进入网页对话。
  &__computer {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--ink-3);
  }

  &__stop {
    flex-shrink: 0;
    margin-left: auto;
    border: 1px solid var(--border);
    background: transparent;
    color: var(--ink-3);
    font-size: var(--fs-11);
    line-height: var(--sp-5);
    border-radius: var(--radius-sm);
    padding: 0 var(--sp-2);
    cursor: pointer;
    transition: color var(--dur) var(--ease), border-color var(--dur) var(--ease);

    &:hover:not(:disabled) {
      color: var(--danger);
      border-color: var(--danger);
    }

    &:focus-visible {
      outline: 2px solid var(--accent-ring);
      outline-offset: 2px;
    }

    &:disabled {
      opacity: 0.5;
      cursor: default;
    }
  }
}

@keyframes chat-row-dot-breathe {
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .chat-row__dot {
    animation: none;
  }
}
</style>