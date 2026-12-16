<script setup lang="ts">
// 应用壳：路由视图 + 底部标签栏（仅登录后的主页面显示）。登录态恢复
// （启动时 GET /auth/me）与实时循环的启停在这里编排；收到 auth.lost
// （续期失败）时清状态回登录页。Vant 自带文案（对话框按钮等）经
// ConfigProvider 跟随界面语言。
import { computed, onBeforeUnmount, onMounted, watch, watchEffect } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import vantZhCN from 'vant/es/locale/lang/zh-CN'
import vantEnUS from 'vant/es/locale/lang/en-US'
import { onAuthLost } from '@/api/authEvents'
import { hasTokens } from '@/api/storage'
import { startRealtime, stopRealtime } from '@/realtime/wiring'
import SideNav from '@/components/SideNav.vue'
import StepUpModal from '@/components/StepUpModal.vue'
import { useAuthStore } from '@/stores/auth'
import { useRequestsStore } from '@/stores/requests'
import { useNoticesStore } from '@/stores/notices'
import { useRealtimeStore } from '@/stores/realtime'
import { useStepUpStore } from '@/stores/stepUp'

const { t, locale } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const stepUp = useStepUpStore()
// 注册请求层拦截器：全局只挂一个邮箱安全验证弹窗（票 26）。
stepUp.install()

// 文档标题跟随界面语言（浏览器标签页与 PWA 标题一致）。
watchEffect(() => {
  document.title = t('app.title')
})

// vantLocale 把应用语言映射到 Vant 内置语言包。
const vantLocale = computed(() => (locale.value === 'en-US' ? vantEnUS : vantZhCN))

// tabPaths 是显示底部标签栏的主页面；详情类页面全屏。票 45：会话页并入
// /chat（/sessions 重定向到这里），标签栏在列表态显示、进入对话则不显示。
const tabPaths = ['/', '/history', '/chat', '/tokens', '/settings'] as const
const showTabbar = computed(() => auth.isAuthed && (tabPaths as readonly string[]).includes(route.path))

let offLost: (() => void) | null = null

// 实时循环跟着登录态走：表单登录成功（isAuthed 翻转）立即启动循环——
// 此前只有“启动时已有凭证”的 bootstrap 路径会启动，登录进来的会话
// 没有长轮询，收件箱收不到 request.created/updated，只能靠手动刷新。
// startRealtime/stopRealtime 都幂等，重复触发无副作用。登录后顺带拉一次
// 邮箱安全验证状态：设置页的“已通过安全验证”指示器用它。
watch(
  () => auth.isAuthed,
  (authed) => {
    if (authed) {
      startRealtime()
      stepUp.loadStatus().catch(() => undefined)
    } else {
      stopRealtime()
    }
  },
)

onMounted(() => {
  if (hasTokens()) {
    auth.bootstrap().finally(() => {
      if (auth.isAuthed) startRealtime()
    })
  }
  // 续期彻底失败：停循环、清状态、回登录页（保留去向由守卫给出）。
  offLost = onAuthLost(() => {
    stopRealtime()
    auth.user = null
    useRequestsStore().$reset()
    useNoticesStore().reset()
    useRealtimeStore().reset()
    if (route.path !== '/login') router.replace('/login')
  })
})

onBeforeUnmount(() => {
  offLost?.()
})
</script>

<template>
  <van-config-provider :locale="vantLocale">
    <div class="app-shell">
      <SideNav v-if="showTabbar || auth.isAuthed" />
      <router-view v-slot="{ Component }">
        <transition name="page" mode="out-in">
          <component :is="Component" />
        </transition>
      </router-view>
      <!-- 邮箱安全验证弹窗：全局唯一，验证通过后原请求自动重试。 -->
      <StepUpModal />
      <van-tabbar v-if="showTabbar" route placeholder>
        <van-tabbar-item to="/" icon="notes-o">{{ t('nav.inbox') }}</van-tabbar-item>
        <van-tabbar-item to="/history" icon="clock-o">{{ t('nav.history') }}</van-tabbar-item>
        <van-tabbar-item to="/chat" icon="chat-o">{{ t('nav.sessions') }}</van-tabbar-item>
        <van-tabbar-item to="/tokens" icon="certificate">{{ t('nav.tokens') }}</van-tabbar-item>
        <van-tabbar-item to="/settings" icon="setting-o">{{ t('nav.settings') }}</van-tabbar-item>
      </van-tabbar>
    </div>
  </van-config-provider>
</template>

<style lang="scss">
@use '@/styles/app.scss';
</style>
