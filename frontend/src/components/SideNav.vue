<script setup lang="ts">
// 桌面端左侧导航（≥1024px 由全局样式接管布局；组件始终挂载，窄宽度下
// 由 CSS 隐藏）。品牌字标、主导航（管理员项按角色显示）、底部当前账号
// 与退出登录。退出与设置页同一条链路：确认 → 停实时 → 登出 → 清状态。
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { showConfirmDialog } from 'vant'
import { stopRealtime } from '@/realtime/wiring'
import { useAuthStore } from '@/stores/auth'
import { useRequestsStore } from '@/stores/requests'
import { useNoticesStore } from '@/stores/notices'
import { useRealtimeStore } from '@/stores/realtime'

const { t } = useI18n({ useScope: 'global' })
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

interface NavItem {
  to: string
  icon: string
  label: string
  // match 判断当前路径是否落在该项之下（含详情页）。
  match: (path: string) => boolean
}

const items = computed<NavItem[]>(() => {
  const base: NavItem[] = [
    { to: '/', icon: 'notes-o', label: t('nav.inbox'), match: (p) => p === '/' || p.startsWith('/requests') || p.startsWith('/notices') },
    { to: '/history', icon: 'clock-o', label: t('nav.history'), match: (p) => p.startsWith('/history') },
    // 票 45：“会话”入口指向聊天页 /chat（/sessions 只是重定向）。
    { to: '/chat', icon: 'chat-o', label: t('nav.sessions'), match: (p) => p.startsWith('/chat') },
    { to: '/tokens', icon: 'certificate', label: t('nav.tokens'), match: (p) => p.startsWith('/tokens') },
    { to: '/settings', icon: 'setting-o', label: t('nav.settings'), match: (p) => p.startsWith('/settings') },
  ]
  if (auth.user?.role === 'admin') {
    base.push({ to: '/admin', icon: 'shield-o', label: t('admin.title'), match: (p) => p.startsWith('/admin') })
  }
  return base
})

function isActive(item: NavItem): boolean {
  return item.match(route.path)
}

// signOut 与 SettingsView 的退出同一条链路（确认 → 停实时 → 登出 → 清状态）。
const signingOut = ref(false)
async function signOut(): Promise<void> {
  if (signingOut.value) return
  try {
    await showConfirmDialog({
      title: t('settings.logout'),
      message: t('settings.logoutConfirm'),
      confirmButtonText: t('common.confirm'),
      cancelButtonText: t('common.cancel'),
    })
  } catch {
    return // 用户取消
  }
  signingOut.value = true
  try {
    stopRealtime()
    await auth.signOut()
    useRequestsStore().$reset()
    useNoticesStore().reset()
    useRealtimeStore().reset()
    await router.replace('/login')
  } finally {
    signingOut.value = false
  }
}
</script>

<template>
  <aside class="side-nav">
    <router-link to="/" class="side-nav__brand">
      <span class="side-nav__mark" aria-hidden="true">H</span>
      <span class="side-nav__name">Hermes</span>
    </router-link>

    <nav class="side-nav__items">
      <router-link
        v-for="item in items"
        :key="item.to"
        :to="item.to"
        class="side-nav__item"
        :class="{ 'side-nav__item--active': isActive(item) }"
      >
        <van-icon :name="item.icon" class="side-nav__icon" />
        <span>{{ item.label }}</span>
      </router-link>
    </nav>

    <div class="side-nav__foot">
      <div class="side-nav__email" :title="auth.user?.email ?? ''">{{ auth.user?.email ?? '—' }}</div>
      <button type="button" class="side-nav__signout" :disabled="signingOut" data-testid="sidebar-signout" @click="signOut">
        <van-icon name="revoke" />
        <span>{{ t('settings.logout') }}</span>
      </button>
    </div>
  </aside>
</template>

<style lang="scss" scoped>
// 窄宽度整个隐藏：布局只属于桌面断点。
.side-nav {
  display: none;
}

@media (min-width: 1024px) {
  .side-nav {
    display: flex;
    flex-direction: column;
    position: fixed;
    left: 0;
    top: 0;
    bottom: 0;
    width: 220px;
    padding: var(--sp-4) var(--sp-3);
    background: var(--surface);
    border-right: 1px solid var(--border);
    z-index: 20;
  }
}

.side-nav__brand {
  display: flex;
  align-items: center;
  gap: var(--sp-2);
  padding: var(--sp-1) var(--sp-2) var(--sp-4);
  text-decoration: none;
}

.side-nav__mark {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border-radius: 8px;
  background: linear-gradient(135deg, var(--accent), var(--accent-strong));
  color: #fff;
  font-size: var(--fs-15);
  font-weight: 700;
}

.side-nav__name {
  font-size: var(--fs-15);
  font-weight: 700;
  letter-spacing: 0.04em;
  color: var(--ink-1);
}

.side-nav__items {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.side-nav__item {
  display: flex;
  align-items: center;
  gap: var(--sp-3);
  padding: 9px var(--sp-3);
  border-radius: var(--radius-sm);
  font-size: var(--fs-13);
  font-weight: 500;
  color: var(--ink-2);
  text-decoration: none;
  transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

  &:hover {
    background: var(--surface-2);
    color: var(--ink-1);
  }

  &--active,
  &--active:hover {
    background: var(--accent-tint);
    color: var(--accent-strong);
    font-weight: 600;
  }
}

.side-nav__icon {
  font-size: 17px;
}

.side-nav__foot {
  margin-top: auto;
  padding: var(--sp-3) var(--sp-2) 0;
  border-top: 1px solid var(--border);
}

.side-nav__email {
  font-size: var(--fs-12);
  color: var(--ink-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  margin-bottom: var(--sp-2);
}

.side-nav__signout {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  padding: 7px var(--sp-2);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--ink-2);
  font-size: var(--fs-13);
  cursor: pointer;
  transition: background var(--dur) var(--ease), color var(--dur) var(--ease);

  &:hover:not(:disabled) {
    background: var(--danger-tint);
    color: var(--danger);
  }

  &:disabled {
    opacity: 0.6;
  }
}
</style>
