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
</script>

<template>
  <div class="sessions-page">
    <van-nav-bar :title="t('sessions.title')" />
    <van-loading v-if="state === 'loading'" class="sessions-page__loading" />
    <van-empty v-else-if="state === 'error'" :description="t('common.loadFailed')">
      <van-button size="small" plain @click="refresh">{{ t('common.retry') }}</van-button>
    </van-empty>
    <van-empty v-else-if="sessions.length === 0" data-testid="sessions-empty" :description="t('sessions.empty')" />
    <van-cell-group v-else inset data-testid="sessions-list">
      <van-cell
        v-for="session in sessions"
        :key="session.id"
        :title="session.project_name === undefined || session.project_name === '' ? session.id : session.project_name"
        :label="`${session.token_name ?? ''}${session.cwd === undefined ? '' : (session.token_name === undefined ? '' : ' · ') + session.cwd}`"
        is-link
        :to="`/sessions/${session.id}`"
      >
        <template #value>
          <span class="sessions-page__state">{{ stateLabel(session) }}</span>
          <span v-if="session.last_event_at !== undefined && session.last_event_at !== null" class="sessions-page__time">{{ formatDate(session.last_event_at) }}</span>
        </template>
      </van-cell>
    </van-cell-group>
  </div>
</template>

<style lang="scss" scoped>
.sessions-page {
  padding-bottom: 60px;

  &__loading {
    padding: 32px;
    text-align: center;
  }

  &__state {
    font-size: 12px;
    color: var(--van-primary-color, #1989fa);
  }

  &__time {
    display: block;
    font-size: 12px;
    color: var(--van-text-color-3, #c8c9cc);
  }
}
</style>
