<script setup lang="ts">
// 会话列表（system-design 第 7 节 /sessions，api.md 第 8 节；票 06，spec 4.4）：
// 每行分得清、看得出哪里在等——展示名、短标识、子代理标记、状态徽标
// （读视图校正后的 state）、“N 条待处理”徽标（大于 0 才显示）与相对时间
// （悬停标题保留绝对时间，超过 24 小时回退绝对时间）；ended 行置灰。
// 页首挂代理面板（remote-agent 票 05，spec 3.11）：新建远程会话与可续开
// 列表的入口；agent 来源的行带“远程”标记。
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { listClaudeSessions } from '@/api/endpoints'
import type { SessionSummary } from '@/api/schema'
import { formatDate, formatRelative } from '@/utils/format'
import AgentPanel from '@/components/AgentPanel.vue'
import AppHeader from '@/components/AppHeader.vue'

const { t } = useI18n({ useScope: 'global' })

type PageState = 'loading' | 'ready' | 'error'

const state = ref<PageState>('loading')
const sessions = ref<SessionSummary[]>([])

onMounted(() => {
  refresh().catch(() => undefined)
})

async function refresh(): Promise<void> {
  state.value = 'loading'
  try {
    sessions.value = await listClaudeSessions()
    state.value = 'ready'
  } catch (err) {
    state.value = 'error'
    showToast(err instanceof ApiError ? err.message : t('common.loadFailed'))
  }
}

function stateLabel(session: SessionSummary): string {
  if (session.state === undefined) return ''
  const keys: Record<string, string> = {
    running: 'sessions.stateRunning',
    waiting: 'sessions.stateWaiting',
    idle: 'sessions.stateIdle',
    ended: 'sessions.stateEnded',
  }
  const key = keys[session.state]
  return key === undefined ? session.state : t(key)
}

// sessionName 会话行的展示名（票 02/06）：display_name 是后端派生的
// 展示名（标题优先，恒带），直接用它；旧服务端缺键时本地按同一优先级
// 兜底：title → 项目名 → 会话 ID（与既有兜底一致）。
function sessionName(session: SessionSummary): string {
  if (session.display_name !== '') return session.display_name
  if (session.title !== undefined && session.title !== '') return session.title
  if (session.project_name === undefined || session.project_name === '') return session.id
  return session.project_name
}

// relativeLabel 相对时间的文案（票 06）：formatRelative 只给单位键与
// 数字，双语在这里拼；超过 24 小时（或解析失败）直接用它回退的绝对文本。
function relativeLabel(iso: string): string {
  const rel = formatRelative(iso, new Date())
  if (rel.unit === 'justNow') return t('time.justNow')
  if (rel.unit === 'minutes') return t('time.minutesAgo', { n: rel.count })
  if (rel.unit === 'hours') return t('time.hoursAgo', { n: rel.count })
  return rel.text
}
</script>

<template>
  <div class="sessions-page">
    <AppHeader :title="t('sessions.title')" />
    <!-- 代理面板（票 05）：自带降级（接口不可用/无代理时整块隐藏），不
         参与下面的 loading/error 状态机——面板拉不到不该拖垮会话列表。 -->
    <AgentPanel />
    <van-skeleton v-if="state === 'loading'" class="sessions-page__skeleton" title :row="2" :loading="true" />
    <van-skeleton v-if="state === 'loading'" class="sessions-page__skeleton" title :row="2" :loading="true" />
    <van-empty v-else-if="state === 'error'" :description="t('common.loadFailed')">
      <van-button size="small" plain type="primary" @click="refresh">{{ t('common.retry') }}</van-button>
    </van-empty>
    <van-empty v-else-if="sessions.length === 0" data-testid="sessions-empty" :description="t('sessions.empty')" />
    <div v-else class="sessions-page__list" data-testid="sessions-list">
      <van-cell
        v-for="session in sessions"
        :key="session.id"
        class="sessions-page__row"
        :class="{ 'sessions-page__row--ended': session.state === 'ended' }"
        data-testid="sessions-row"
        is-link
        :to="`/sessions/${session.id}`"
      >
        <template #title>
          <div class="sessions-page__head">
            <span class="sessions-page__name">{{ sessionName(session) }}</span>
            <span v-if="session.short_key !== ''" class="sessions-page__key tabular">{{ session.short_key }}</span>
            <span v-if="session.sub_agent" class="sessions-page__sub" data-testid="sessions-subagent">{{ t('inbox.subAgent') }}</span>
            <!-- 远程来源标记（remote-agent 票 05）：source=agent 才渲染；
                 旧服务端缺 source 解析为 hook，不出现。 -->
            <span v-if="session.source === 'agent'" class="sessions-page__remote" data-testid="sessions-remote">{{ t('sessions.remoteSource') }}</span>
            <span class="sessions-page__state" :class="`sessions-page__state--${session.state ?? 'idle'}`" data-testid="sessions-state">{{ stateLabel(session) }}</span>
            <span
              v-if="(session.pending_requests ?? 0) > 0"
              class="sessions-page__pending"
              data-testid="sessions-pending"
            >{{ t('sessions.pendingCount', { n: session.pending_requests ?? 0 }) }}</span>
          </div>
        </template>
        <template #label>
          {{ `${session.token_name ?? ''}${session.cwd === undefined ? '' : (session.token_name === undefined ? '' : ' · ') + session.cwd}` }}
        </template>
        <template #value>
          <span
            v-if="session.last_event_at !== undefined && session.last_event_at !== null"
            class="sessions-page__time tabular"
            data-testid="sessions-time"
            :title="formatDate(session.last_event_at)"
          >{{ relativeLabel(session.last_event_at) }}</span>
        </template>
      </van-cell>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.sessions-page {
  padding-bottom: calc(60px + var(--sp-4));

  &__skeleton {
    margin: var(--sp-4);
    padding: var(--sp-3);
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: var(--radius-md);
  }

  &__list {
    padding: var(--sp-3) var(--sp-4) 0;
    max-width: var(--col-max);
    margin: 0 auto;
    width: 100%;

    :deep(.van-cell-group--inset),
    .van-cell {
      background: var(--surface);
      border: 1px solid var(--border);
      border-radius: var(--radius-md);
      margin-bottom: var(--sp-2);
      box-shadow: var(--shadow-xs);
    }

    // ended 行置灰（票 06）：/exit 或到期清理后的行弱化显示，但仍可点开
    // 看历史。修饰类挂在行根元素上，隔了 vant 组件要穿透作用域。
    :deep(.van-cell.sessions-page__row--ended) {
      opacity: 0.55;
    }
  }

  &__name {
    font-weight: 600;
    margin-right: var(--sp-2);
  }

  // 行内徽标行（票 06）：短标识、子代理、状态与待处理数排成一行小徽标。
  &__head {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-2);
    min-width: 0;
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

  // “远程”来源标记（remote-agent 票 05）：agent 托管的会话行与本地
  // hook 上报区分开，用强调色系与子代理标记区分开。
  &__remote {
    flex-shrink: 0;
    font-size: var(--fs-11);
    color: var(--accent-strong);
    background: var(--accent-tint);
    border-radius: 4px;
    padding: 0 5px;
    line-height: 18px;
  }

  // “N 条待处理”（票 06）：只看得出哪里在等，警示色，只在实际在等时出现。
  &__pending {
    flex-shrink: 0;
    font-size: var(--fs-11);
    font-weight: 600;
    color: var(--warning);
    background: var(--warning-tint);
    border-radius: 4px;
    padding: 1px 7px;
  }

  &__state {
    display: inline-block;
    font-size: var(--fs-11);
    font-weight: 600;
    border-radius: 6px;
    padding: 1px 7px;
    background: var(--surface-2);
    color: var(--ink-3);
    vertical-align: 1px;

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
    display: block;
    font-size: var(--fs-12);
    color: var(--ink-4);
  }
}
</style>
