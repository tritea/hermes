// 应用入口：Pinia、路由、vue-i18n（zh-CN 默认）与 Vant。实时长轮询由
// App.vue 在登录态恢复后启动。
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import vant from 'vant'
import 'vant/lib/index.css'
import { createAppI18n } from '@/i18n'
import { createAppRouter } from '@/router'
import App from './App.vue'
import '@/styles/app.scss'

const app = createApp(App)
app.use(createPinia())
app.use(createAppI18n())
app.use(createAppRouter())
app.use(vant)
app.mount('#app')
