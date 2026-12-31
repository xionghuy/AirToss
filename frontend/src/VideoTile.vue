<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { FileVideo } from 'lucide-vue-next'

const props = defineProps<{ src: string }>()
const tile = ref<HTMLElement>()
const image = ref(''), duration = ref('')
const controller = new AbortController()
let observer: IntersectionObserver | undefined
async function load() {
  try {
    const response = await fetch(props.src, { signal: controller.signal })
    const seconds = Number(response.headers.get('X-AirToss-Duration'))
    if (seconds > 0) {
      const pad = (n: number) => String(n).padStart(2, '0')
      const hours = Math.floor(seconds / 3600)
      duration.value = (hours ? `${hours}:` : '') + `${pad(Math.floor(seconds / 60) % 60)}:${pad(seconds % 60)}`
    }
    if (response.ok && response.headers.get('Content-Type')?.startsWith('image/')) {
      const blob = await response.blob()
      if (!controller.signal.aborted) image.value = URL.createObjectURL(blob)
    }
  } catch { /* Keep the video icon if the system has no decoder. */ }
}
onMounted(() => {
  observer = new IntersectionObserver(entries => {
    if (!entries.some(e => e.isIntersecting)) return
    observer?.disconnect()
    void load()
  }, { rootMargin: '100px' })
  observer.observe(tile.value!)
})
onUnmounted(() => {
  observer?.disconnect()
  controller.abort()
  if (image.value) URL.revokeObjectURL(image.value)
})
</script>

<template>
  <span ref="tile" class="videoTile">
    <FileVideo />
    <img v-if="image" :src="image" alt="" />
    <span v-if="duration" class="videoTime">{{ duration }}</span>
  </span>
</template>

<style scoped>
.videoTile { display: grid; place-items: center; position: absolute; inset: 0; }
.videoTime {
  position: absolute; inset: auto 0 0; text-align: center; font-size: 10px; line-height: 14px;
  color: white; background: #0009; font-variant-numeric: tabular-nums;
}
</style>
