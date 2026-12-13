<script setup lang="ts">
// 会话列表页（system-design 第 7 节 /sessions，api.md 第 8 节）：票 16
// （spec 决策 23）起只保留一个会话列表——与对话工作台同一分组组件
// （ChatSessionList，按 cwd 分组、组头可折叠），数据同源（sessions 列表
// 接口），点行仍进会话详情（既有导航语义）。页首代理面板（remote-agent
// 票 05，spec 3.11）保留在本页顶部：新建远程会话与可续开列表的入口。
import { onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { showToast } from 'vant'
import { ApiError } from '@/api/client'
import { listClaudeSessions } from '@/api/endpoints'
import type { SessionSummary } from '@/api/schema'
import AgentPanel from '@/components/AgentPanel.vue'
import AppHeader from '@/components/AppHeader.vue'
import ChatSessionList from '@/components/ChatSessionList.vue'

const { t } = useI18n({ useScope: 'global' })
const router = useRouter()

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

// openSession 点行进详情：/sessions 页的行入口保持进会话详情（决策 22 的
// “进对话统一去工作台”指对话入口，列表行的详情页仍承载收件箱/指令队列/
// 时间线）。
function openSession(id: string): void {
  void router.push(`/sessions/${id}`)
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
    <!-- 分组列表（票 16）：与工作台同组件同形态；/sessions 页没有“当前
         会话”，currentID 恒空串（无高亮行）。 -->
    <div v-else class="sessions-page__list" data-testid="sessions-list">
      <ChatSessionList :sessions="sessions" :currentID="''" @select="openSession" />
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
  }
}
</style>
