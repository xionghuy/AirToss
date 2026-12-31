<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Clock6, Clock12, Infinity as Unlimited } from 'lucide-vue-next'
import ChoicePicker from './ChoicePicker.vue'
import type { Config } from './api'

const props = defineProps<{ config: Config; expires?: number; busy: boolean }>()
const emit = defineEmits<{ change: [minutes: number] }>()
const durations = [
  { id: '30', name: '30 分钟', icon: Clock6 },
  { id: '60', name: '60 分钟', icon: Clock12 },
  { id: '0', name: '不限时', icon: Unlimited },
] as const
const selected = computed(() => props.config.temporary ? String(props.config.minutes) : '0')
const now = ref(Date.now())
watch(() => props.expires, (end, _, cleanup) => {
  if (!end) return
  now.value = Date.now()
  const tick = window.setInterval(() => (now.value = Date.now()), 1000)
  cleanup(() => clearInterval(tick))
}, { immediate: true })
const caption = computed(() => {
  if (!props.expires) {
    // Keep a previously saved custom duration accurate until the user changes it.
    const { temporary, minutes } = props.config
    if (temporary) return minutes >= 100 ? `${minutes} 分` : `${minutes} 分钟`
    return
  }
  const remaining = Math.max(0, Math.ceil((props.expires - now.value) / 1000))
  const minutes = String(Math.floor(remaining / 60)).padStart(2, '0')
  return `${minutes}:${String(remaining % 60).padStart(2, '0')}`
})
</script>

<template>
  <ChoicePicker
    class="shareDuration"
    label="共享时长"
    menu-id="share-durations"
    :options="durations"
    :model-value="selected"
    :placeholder="caption"
    :disabled="busy"
    @update:model-value="emit('change', Number($event))"
  />
</template>
