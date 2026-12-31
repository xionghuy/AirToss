import { createApp } from 'vue'
import App from './App.vue'
import { desktop } from './api'
import './style.css'
import './dark.css'

if (desktop) document.documentElement.classList.add('desktop-window')
createApp(App).mount('#app')
