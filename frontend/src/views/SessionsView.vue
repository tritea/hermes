<script setup lang="ts">
// 会话列表（system-design 第 7 节 /sessions，api.md 第 8 节票 14 落地）：
// 状态、来源 Token、项目目录与最近活动，最近活动的在前。
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { listClaudeSessions } from '@/api/endpoints'
import type { SessionSummary } from '@/api/schema'
import { formatDate } from '@/utils/format'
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

// sessionName 会话行的展示名（票 P2-02）：自定义标题优先，没有回退
// 项目名，都没有退回会话 ID（与既有兜底一致）。
function sessionName(session: SessionSummary): string {
  if (session.title !== undefined && session.title !== '') return session.title
  if (session.project_name === undefined || session.project_name === '') return session.id
  return session.project_name
}
</script>

<template>
  <div class="sessions-page">
    <AppHeader :title="t('sessions.title')" />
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
        is-link
        :to="`/sessions/${session.id}`"
      >
        <template #title>
          <span class="sessions-page__name">{{ sessionName(session) }}</span>
          <span class="sessions-page__state" :class="`sessions-page__state--${session.state ?? 'idle'}`">{{ stateLabel(session) }}</span>
        </template>
        <template #label>
          {{ `${session.token_name ?? ''}${session.cwd === undefined ? '' : (session.token_name === undefined ? '' : ' · ') + session.cwd}` }}
        </template>
        <template #value>
          <span v-if="session.last_event_at !== undefined && session.last_event_at !== null" class="sessions-page__time tabular">{{ formatDate(session.last_event_at) }}</span>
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
  }

  &__name {
    font-weight: 600;
    margin-right: var(--sp-2);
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
