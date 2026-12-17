import { createApp, ref } from 'vue'
import './style.css'
import App from './App.vue'

import router from './router/index'
import { initLocale, onLocaleChange, setLocaleTracker, t } from './i18n'
import { initDataSource } from './services/datasource'

import {orderMessage,CustomMessage}  from "./customessage"
import WKSDK from 'wukongimjssdk'


// Register custom message
WKSDK.shared().register(orderMessage,()=>new CustomMessage());

const currentLocaleRef = ref(initLocale())
setLocaleTracker(() => {
  void currentLocaleRef.value
})
document.title = t('appTitle')
onLocaleChange((next) => {
  currentLocaleRef.value = next
  document.title = t('appTitle')
})

const appVue = createApp(App)
appVue.use(router)
appVue.mount('#app')

initDataSource()

