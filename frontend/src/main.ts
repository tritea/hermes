// 应用入口：Pinia、路由、vue-i18n（zh-CN 默认）与 Vant。实时长轮询由
// App.vue 在登录态恢复后启动。
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import vant from 'vant'
import 'vant/lib/index.css'
import { createAppI18n } from '@/i18n'
import { createAppRouter } from '@/router'
import { installGlobalViewportScrollReset } from '@/viewport/scrollReset'
import App from './App.vue'
import '@/styles/app.scss'

// 移动端键盘收起后的文档滚动复位（全局，注册一次）：iOS Safari 等引擎在
// 键盘收起后不还原文档的滚动偏移，列表页/底栏与输入区下方会多出一条固定
// 空隙。没有 visualViewport 的环境（老 WebView/桌面）安全空转；具体监听
// 与复位见 src/viewport/scrollReset。对话页输入框另有 blur 触发的复位。
installGlobalViewportScrollReset()

const app = createApp(App)
app.use(createPinia())
app.use(createAppI18n())
app.use(createAppRouter())
app.use(vant)
app.mount('#app')
