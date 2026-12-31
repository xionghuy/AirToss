<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import ChoicePicker from './ChoicePicker.vue'
import PhotoViewer from './PhotoViewer.vue'
import {
  ChevronRight,
  Moon,
  Sun,
  Shuffle,
  LockKeyholeOpen,
  Tablet,
  Users,
  Minus,
  Square,
  X,
  Copy,
  Smartphone,
  FolderOpen,
  FolderSync,
  RefreshCw,
  Image,
  Upload,
  ArrowUp,
  Download,
  Folder,
  File,
  FileText,
  FileVideo,
  Send,
  QrCode,
  Monitor,
  ExternalLink,
  LoaderCircle,
  Check,
  LockKeyhole,
  CornerDownLeft,
} from 'lucide-vue-next'
import {
  desktop,
  runtime,
  type Config,
  type Entry,
  type State,
  api,
  RequestError,
  clock,
  fileTime,
  size,
  upload,
} from './api'

const state = ref<State>({
  me: '',
  host: '',
  messages: [],
  devices: [],
  dark: document.documentElement.dataset.theme === 'dark',
})
const themeLabel = computed(() => (state.value.dark ? '切换到浅色模式' : '切换到深色模式'))
// Keep the host's setting separate so an iPhone can return to it when Dark Mode ends.
const phoneScheme = !desktop && /iPhone/.test(navigator.userAgent)
  ? window.matchMedia('(prefers-color-scheme: dark)')
  : null
const phoneDark = ref(phoneScheme?.matches ?? false)
function syncPhoneScheme() {
  phoneDark.value = phoneScheme?.matches ?? false
}
if (phoneScheme) {
  phoneScheme.addEventListener('change', syncPhoneScheme)
  onUnmounted(() => phoneScheme.removeEventListener('change', syncPhoneScheme))
}
watch(
  () => state.value.dark || phoneDark.value,
  (dark) => {
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
    document.querySelector('meta[name="color-scheme"]')?.setAttribute('content', dark ? 'only dark' : 'only light')
    document.querySelector('meta[name="theme-color"]')?.setAttribute('content', dark ? '#000000' : '#ffffff')
  },
  { immediate: true },
)
const online = ref(false),
  waiting = ref(true),
  locked = ref(false),
  shell = ref<HTMLElement>(),
  pinInput = ref<HTMLInputElement>(),
  pin = ref(''),
  loginError = ref('')
const running = computed(() => !!state.value.url)
const ios =
  !desktop &&
  (/iPhone|iPad|iPod/.test(navigator.userAgent) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1))
const photo = ref<Entry>()
const address = location.host
const files = ref<Entry[]>([]),
  dir = ref(''),
  loading = ref(false),
  fileError = ref('')
const pendingFolder = ref(''),
  busy = ref(false),
  selecting = ref(false),
  dragging = ref(false)
const preview = ref(''),
  fileInput = ref<HTMLInputElement>()
const toast = ref(''),
  fallback = ref(''),
  notice = ref(''),
  move = ref({ title: '', done: 0, total: 0, speed: 0 })
const text = ref(''),
  target = ref('all'),
  composer = ref<HTMLTextAreaElement>(),
  messages = ref<HTMLElement>(),
  tab = ref('files')
const readKey = 'airtoss:last-read'
const lastRead = ref('')
const lastIncoming = computed(() => {
  const { me, messages } = state.value
  const incoming = messages.filter((m) => m.from !== me).at(-1)
  // The server assigns a new device ID for each login, even at the same address.
  return incoming ? `${me}:${incoming.time}` : ''
})
const unread = computed(() => !!lastIncoming.value && lastIncoming.value !== lastRead.value)
function markChatRead() {
  if (desktop || tab.value !== 'chat' || document.hidden || locked.value || waiting.value || !unread.value) return
  lastRead.value = lastIncoming.value
  try {
    localStorage.setItem(readKey, lastRead.value)
  } catch {
    // Keep the in-memory marker when site storage is disabled.
  }
}
watch([tab, lastIncoming, locked, waiting], markChatRead)
const chats = computed(() =>
  state.value.messages.filter(
    (m) => target.value === 'all' || [m.from, m.to].includes(target.value) || m.to === 'all',
  ),
)
const chatReady = computed(() => (desktop ? running.value && state.value.devices.length > 0 : online.value))
const recipients = computed(() => [
  { id: 'all', name: '全部设备', icon: Users },
  ...state.value.devices.map(({ id, name }) => ({
    id,
    name,
    icon: name.startsWith('iPad') ? Tablet : /^(iPhone|Android)/.test(name) ? Smartphone : Monitor,
  })),
])
const pinModes = [
  { id: 'random', name: '随机生成', hint: '每次开启共享时更新', caption: '随机 PIN 码', icon: Shuffle },
  { id: 'fixed', name: '固定密码', hint: '始终为 0000', caption: '固定 PIN 码 0000', icon: LockKeyhole },
  { id: 'none', name: '无需 PIN 码', icon: LockKeyholeOpen },
] as const
const current = computed(() => dir.value.split('/').pop() || '共享文件')
let timer: number,
  progressStart = 0,
  request = 0,
  refreshId = 0,
  socket: WebSocket | undefined,
  retry: number

function tell(value: unknown) {
  toast.value = value instanceof Error ? value.message : String(value)
  clearTimeout(timer)
  timer = window.setTimeout(() => (toast.value = ''), 3600)
}
async function copy(value: string) {
  try {
    if (desktop) {
      if (!(await runtime.ClipboardSetText(value))) throw Error()
    } else if (navigator.clipboard && window.isSecureContext) await navigator.clipboard.writeText(value)
    else {
      const t = document.createElement('textarea')
      t.value = value
      t.style.position = 'fixed'
      t.style.opacity = '0'
      document.body.append(t)
      t.select()
      t.setSelectionRange(0, value.length)
      const ok = document.execCommand('copy')
      t.remove()
      if (!ok) throw Error()
    }
    tell('已复制')
  } catch {
    fallback.value = value
  }
}
async function loadFiles(path = dir.value) {
  const id = ++request
  loading.value = true
  try {
    const items = desktop
      ? await desktop.Files(path)
      : await api<Entry[]>('files?' + new URLSearchParams({ dir: path }))
    if (id !== request) return
    files.value = items
    dir.value = path
    fileError.value = ''
  } catch (e) {
    if (id !== request) return
    if (e instanceof RequestError && e.status === 401) {
      void connect()
      return
    }
    if (path !== dir.value) tell(e)
    else {
      fileError.value = e instanceof Error ? e.message : String(e)
      files.value = []
    }
  } finally {
    if (id === request) loading.value = false
  }
}
async function sync() {
  const id = ++refreshId
  const latest = desktop ? await desktop.State() : await api<State>('state')
  if (id !== refreshId) return
  if (desktop) {
    if (latest.devices.length === 1) target.value = latest.devices[0].id
    else if (target.value !== 'all' && !latest.devices.some((x) => x.id === target.value))
      target.value = 'all'
  }
  state.value = latest
  await loadFiles()
}
function suspend() {
  online.value = false
  waiting.value = false
  clearTimeout(retry)
  retry = window.setTimeout(() => connect(), 2500)
}

// Some Android browsers shrink only the visual viewport for their toolbar or keyboard.
function fitGuestViewport() {
  const viewport = window.visualViewport
  let frame = 0
  let lastHeight = 0
  function fit() {
    frame = 0
    const page = shell.value
    if (!page || (viewport && viewport.scale > 1.01)) return // Preserve pinch zoom.
    const height = Math.floor(Math.min(
      document.documentElement.clientHeight, window.innerHeight, viewport?.height || window.innerHeight,
    ))
    if (height <= 0 || height === lastHeight) return
    lastHeight = height
    const pane = messages.value
    const atBottom = pane && pane.scrollHeight - pane.scrollTop - pane.clientHeight <= 2
    page.style.maxHeight = `${height}px`
    page.toggleAttribute('data-compact', height <= 560)
    page.toggleAttribute('data-short', height <= 340)
    if (pane && atBottom) pane.scrollTop = pane.scrollHeight
  }
  function schedule() {
    if (!frame) frame = requestAnimationFrame(fit)
  }
  fit()
  window.addEventListener('resize', schedule)
  window.addEventListener('pageshow', schedule)
  viewport?.addEventListener('resize', schedule)
  viewport?.addEventListener('scroll', schedule)
  return () => {
    cancelAnimationFrame(frame)
    window.removeEventListener('resize', schedule)
    window.removeEventListener('pageshow', schedule)
    viewport?.removeEventListener('resize', schedule)
    viewport?.removeEventListener('scroll', schedule)
  }
}
let stopFitting: (() => void) | undefined
let stopRestoring: (() => void) | undefined
function restoreAfterKeyboard() {
  stopRestoring?.()
  const viewport = window.visualViewport
  function reset() {
    if (locked.value || document.activeElement?.matches('input, textarea, [contenteditable]')) return
    if (viewport && viewport.scale > 1) return
    shell.value?.scrollTo(0, 0)
    window.scrollTo(0, 0)
  }
  let frame = requestAnimationFrame(reset)
  if (!ios) return

  // Safari can pan the page again while the keyboard is retracting.
  function schedule() {
    cancelAnimationFrame(frame)
    frame = requestAnimationFrame(reset)
  }
  viewport?.addEventListener('resize', schedule)
  viewport?.addEventListener('scroll', schedule)
  const timeout = window.setTimeout(() => {
    stopRestoring?.()
    reset()
  }, 600)
  stopRestoring = () => {
    clearTimeout(timeout)
    cancelAnimationFrame(frame)
    viewport?.removeEventListener('resize', schedule)
    viewport?.removeEventListener('scroll', schedule)
    stopRestoring = undefined
  }
}
// iOS can dismiss the keyboard without immediately blurring the textarea.
let keyboardOpen = false
function checkChatKeyboard() {
  const viewport = window.visualViewport
  if (!viewport || viewport.scale !== 1 || document.activeElement !== composer.value) return
  const gap = window.innerHeight - viewport.height
  if (gap > 100) keyboardOpen = true
  else if (keyboardOpen && gap < 50) composer.value?.blur()
}
function startChatInput() {
  if (!ios) return
  stopRestoring?.()
  window.visualViewport?.addEventListener('resize', checkChatKeyboard)
  checkChatKeyboard()
}
function endChatInput() {
  if (!ios) return
  window.visualViewport?.removeEventListener('resize', checkChatKeyboard)
  keyboardOpen = false
  restoreAfterKeyboard()
}
onUnmounted(() => {
  stopFitting?.()
  stopRestoring?.()
  window.visualViewport?.removeEventListener('resize', checkChatKeyboard)
})
let connecting = false
async function connect(code = '') {
  if (connecting || desktop) return
  connecting = true
  clearTimeout(retry)
  if (socket) {
    socket.onclose = null
    socket.close()
    socket = undefined
  }
  try {
    try {
      await sync()
    } catch (e) {
      if (!(e instanceof RequestError && e.status === 401)) throw e
      await api('login', { pin: code })
      await sync()
    }
    if (locked.value) {
      pinInput.value?.blur()
      locked.value = false
      void nextTick(restoreAfterKeyboard)
    }
    loginError.value = ''
    pin.value = ''
    socket = new WebSocket('ws://' + location.host + '/api/live')
    socket.onopen = () => (online.value = true)
    socket.onmessage = () => sync().catch(() => socket?.close())
    socket.onclose = suspend
  } catch (e) {
    if (e instanceof RequestError && [401, 429].includes(e.status)) {
      locked.value = true
      loginError.value = code ? 'PIN 码不正确或请求过于频繁' : ''
    } else suspend()
  } finally {
    waiting.value = false
    connecting = false
  }
}
async function service() {
  if (!desktop || busy.value) return
  busy.value = true
  try {
    if (running.value) await desktop.Stop()
    else await desktop.Start()
    await sync()
  } catch (e) {
    tell(e)
    await sync()
  } finally {
    busy.value = false
  }
}
async function toggleTheme() {
  if (!desktop || busy.value) return
  busy.value = true
  try {
    await desktop.SetDark(!state.value.dark)
    await sync()
  } catch (e) {
    tell(e)
  } finally {
    busy.value = false
  }
}
async function choosePIN(pinMode: Config['pinMode']) {
  const cfg = state.value.config
  if (!desktop || !cfg || running.value || busy.value || cfg.pinMode === pinMode) return
  busy.value = true
  try {
    await desktop.Configure({ ...cfg, pinMode })
    await sync()
  } catch (e) {
    tell(e)
  } finally {
    busy.value = false
  }
}
async function pickFolder() {
  if (!desktop || busy.value || !state.value.config) return
  try {
    const res = await desktop.PickFolder()
    if (!res || res === state.value.config.folder) return
    pendingFolder.value = res
    if (!running.value) await changeFolder()
  } catch (e) {
    tell(e)
  }
}
async function changeFolder() {
  if (!desktop || busy.value || !pendingFolder.value || !state.value.config) return
  busy.value = true
  const restart = running.value
  const cfg = { ...state.value.config, folder: pendingFolder.value }
  try {
    if (restart) await desktop.Stop()
    await desktop.Configure(cfg)
    dir.value = ''
    pendingFolder.value = ''
    target.value = 'all'
    if (restart) await desktop.Start()
    tell('共享目录已更换')
  } catch (e) {
    pendingFolder.value = ''
    tell(e)
  } finally {
    await sync()
    busy.value = false
  }
}
function progress(done: number, total: number) {
  Object.assign(move.value, { done, total, speed: done / Math.max(0.1, (Date.now() - progressStart) / 1000) })
}
async function transfer(input: (string | File)[]) {
  if (!input?.length || move.value.title || pendingFolder.value || preview.value) return
  const dest = dir.value
  const failures: string[] = []
  let complete = 0,
    last = ''
  for (const [i, f] of input.entries()) {
    const name = typeof f === 'string' ? f.split(/[\\/]/).pop() : f.name
    move.value = { title: `${i + 1}/${input.length}　${name}`, done: 0, total: 0, speed: 0 }
    progressStart = Date.now()
    try {
      last = typeof f === 'string' ? await desktop!.Import(dest, f) : await upload(dest, f, progress)
      complete++
    } catch (e) {
      failures.push(`${name}：${e instanceof Error ? e.message : String(e)}`)
      if (e instanceof RequestError && e.status === 401) {
        void connect()
        break
      }
    }
  }
  move.value.title = ''
  if (failures.length)
    notice.value = `已添加 ${complete} 个，${input.length - complete} 个未完成。${failures[0]}`
  else tell(complete === 1 ? `已添加 ${last}` : `已添加 ${complete} 个文件`)
  await loadFiles()
}
async function choose() {
  if (!desktop) {
    fileInput.value?.click()
    return
  }
  if (selecting.value || move.value.title) return
  selecting.value = true
  try {
    const paths = await desktop.PickFiles()
    if (paths?.length) await transfer(paths)
  } catch (e) {
    tell(e)
  } finally {
    selecting.value = false
  }
}
function selected(event: Event) {
  const input = event.target as HTMLInputElement
  const items = Array.from(input.files || [])
  input.value = ''
  void transfer(items)
}
function drop(e: DragEvent) {
  dragging.value = false
  if (!desktop && e.dataTransfer) void transfer(Array.from(e.dataTransfer.files))
}
function href(f: Entry, inline = false) {
  return (
    '/api/file?' +
    new URLSearchParams({ dir: dir.value, name: f.name, preview: inline ? '1' : '0', v: String(f.time) })
  )
}
function isPhoto(f: Entry) {
  return f.image || (ios && !f.dir && /\.hei[cf]$/i.test(f.name))
}
function openEntry(f: Entry) {
  if (f.dir) void loadFiles([dir.value, f.name].filter(Boolean).join('/'))
  else if (ios && isPhoto(f)) photo.value = f
  else if (f.image) preview.value = href(f, true)
  else if (desktop) desktop.Open(dir.value, f.name).catch(tell)
  else location.assign(href(f))
}
async function send() {
  const value = text.value
  if (!value.trim() || !chatReady.value) return
  try {
    if (desktop) await desktop.Send(target.value, value)
    else await api('message', { text: value })
    if (text.value === value) {
      text.value = ''
      if (ios) composer.value?.blur()
    }
    await sync()
  } catch (e) {
    tell(e)
  }
}
function bottom() {
  nextTick(() => {
    if (messages.value) messages.value.scrollTop = messages.value.scrollHeight
  })
}
watch(() => [chats.value.at(-1)?.time, tab.value, target.value], bottom)
watch(tab, () => {
  if (ios && tab.value !== 'chat') composer.value?.blur()
})
onMounted(async () => {
  window.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      pendingFolder.value = ''
      photo.value = undefined
      preview.value = ''
      fallback.value = ''
    }
  })
  if (desktop) {
    // Keep trackpad gestures inside the pane under the pointer, even at its edges.
    window.addEventListener(
      'wheel',
      (e) => {
        const pane =
          e.target instanceof Element &&
          e.target.closest('.fileList, .messages, textarea, [role="listbox"], .dialog')
        if (
          !pane ||
          Math.abs(e.deltaX) > Math.abs(e.deltaY) ||
          (e.deltaY < 0 && pane.scrollTop <= 0) ||
          (e.deltaY > 0 && pane.scrollTop + pane.clientHeight >= pane.scrollHeight - 1)
        ) {
          e.preventDefault()
        }
      },
      { passive: false },
    )
    runtime.EventsOn('sync', () => sync().catch(tell))
    runtime.EventsOn('progress', progress)
    runtime.OnFileDrop((_x, _y, paths) => transfer(paths), true)
    try {
      await sync()
    } catch (e) {
      tell(e)
    } finally {
      waiting.value = false
    }
  } else {
    if (!ios) stopFitting = fitGuestViewport()
    try {
      lastRead.value = localStorage.getItem(readKey) ?? ''
    } catch {
      // Safari may block site storage.
    }
    window.addEventListener('storage', (event) => {
      if (event.key === readKey && event.newValue) lastRead.value = event.newValue
    })
    void connect()
    document.addEventListener('visibilitychange', () => {
      if (!document.hidden && phoneScheme) syncPhoneScheme()
      if (!document.hidden && !locked.value) {
        markChatRead()
        if (socket?.readyState === WebSocket.OPEN) sync().catch(() => socket?.close())
        else void connect()
      }
    })
  }
})
</script>

<template>
  <div ref="shell" class="shell" :class="desktop ? 'desktop' : 'guest'">
    <header class="between" @dblclick.self="desktop && runtime.WindowToggleMaximise()">
      <div class="brand"><img src="/logo.svg" alt="" />AirToss</div>
      <div v-if="desktop" class="row tools">
        <button :title="themeLabel" :aria-label="themeLabel" :disabled="waiting || busy" @click="toggleTheme">
          <Sun v-if="state.dark" /><Moon v-else />
        </button>
        <button aria-label="最小化" @click="runtime.WindowMinimise"><Minus /></button>
        <button aria-label="最大化或还原" @click="runtime.WindowToggleMaximise"><Square :size="15" /></button>
        <button aria-label="关闭到托盘" title="关闭到托盘" @click="runtime.Quit"><X /></button>
      </div>
      <span v-else class="status" :class="{ on: online }">{{
        online ? '已连接' : locked ? '等待验证' : '连接中'
      }}</span>
    </header>
    <div v-if="waiting" class="empty grow"><LoaderCircle class="spin" />正在连接…</div>
    <form v-else-if="locked" class="login" @submit.prevent="connect(pin)">
      <LockKeyhole />
      <h2>输入连接 PIN 码</h2>
      <p>请输入电脑二维码旁的 4 位数字</p>
      <input
        ref="pinInput"
        v-model="pin"
        placeholder="0000"
        inputmode="numeric"
        pattern="[0-9]{4}"
        maxlength="4"
        required
        autofocus
      />
      <p v-if="loginError" class="warn">{{ loginError }}</p>
      <button class="primary">连接电脑</button>
    </form>
    <template v-else>
      <section v-if="desktop" class="hero between">
        <div class="details">
          <div class="row">
            <b class="status" :class="{ on: running }">{{
              running ? '共享已开启' : '尚未开启共享'
            }}</b><i />{{ running ? '同一局域网内扫码或输入地址连接' : '开启后，局域网设备可访问共享目录' }}
          </div>
          <button v-if="running" class="address" title="复制访问地址" @click="copy(state.url!)">
            {{ state.url?.slice(7, -1) }}<Copy />
          </button>
          <div v-else class="address stopped clip" :title="state.host">{{ state.host }}</div>
          <div class="row controls">
            <button :disabled="busy" :class="running ? 'outline' : 'primary'" @click="service">
              {{ running ? '停止共享' : '开启共享' }}
            </button>
            <span v-if="running" class="row" :title="state.devices.map((v) => v.name).join('、')"
              ><Smartphone :size="16" />{{
                !state.devices.length
                  ? '等待设备连接'
                  : state.devices.length === 1
                    ? state.devices[0].name + ' 已连接'
                    : state.devices.length + ' 台设备在线'
              }}</span
            >
          </div>
        </div>
        <div class="connection">
          <div v-if="state.qr" class="pin" :class="{ inactive: !state.code }">
            <LockKeyhole v-if="state.code" :size="15" />
            PIN 码 <strong v-if="state.code">{{ state.code }}</strong><span v-else>已关闭</span>
          </div>
          <ChoicePicker
            v-else-if="state.config"
            class="pinMode"
            label="PIN 码模式"
            menu-id="pin-modes"
            :options="pinModes"
            :model-value="state.config.pinMode"
            :disabled="busy"
            @update:model-value="choosePIN"
          />
          <button v-if="state.qr" class="qr" title="放大二维码" @click="preview = state.qr">
            <img :src="state.qr" alt="扫码访问共享目录" />
          </button>
          <button v-else class="qr idle" @click="service" :disabled="busy">
            <QrCode /><span>开启后扫码</span>
          </button>
        </div>
      </section>
      <template v-else>
        <div class="host between">
          <div>
            <h2>{{ state.host || '等待电脑连接' }}</h2>
            <small>{{ online ? address : '连接已断开，正在重试…' }}</small>
          </div>
          <img src="/laptop.svg" alt="" />
        </div>
        <input ref="fileInput" hidden type="file" multiple @change="selected" />
        <nav>
          <button :class="{ active: tab === 'files' }" @click="tab = 'files'">共享文件</button>
          <button :class="{ active: tab === 'chat' }" @click="tab = 'chat'">
            文字互传<i v-if="unread" class="unread" />
          </button>
          <button class="muted" aria-label="刷新" @click="sync().catch(tell)">
            <RefreshCw :class="{ spin: loading }" />
          </button>
        </nav>
      </template>
      <main :class="tab">
        <section class="filePane">
          <div v-if="desktop" class="row paneTitle shareFolder">
            <h2>共享目录</h2>
            <span class="clip" :title="state.config?.folder">{{ state.config?.folder }}</span>
            <div class="row folderTools">
              <button title="打开目录" aria-label="打开目录" @click="desktop.Open('', '').catch(tell)">
                <FolderOpen />
              </button>
              <button
                title="更换目录"
                aria-label="更换目录"
                :disabled="busy || !!move.title"
                @click="pickFolder"
              >
                <FolderSync />
              </button>
              <button title="刷新目录" aria-label="刷新目录" @click="loadFiles()">
                <RefreshCw :class="{ spin: loading }" />
              </button>
            </div>
          </div>
          <div v-else class="between paneTitle">
            <h2>共享文件</h2>
          </div>
          <button
            v-if="!desktop"
            class="primary mobileUpload"
            :disabled="!online || !!move.title"
            @click="choose"
          >
            <template v-if="move.title"><LoaderCircle class="spin" />正在上传</template>
            <template v-else><Upload :size="19" />上传文件<small>照片、视频、文档</small></template>
          </button>
          <button
            class="drop"
            :class="{ over: dragging }"
            :disabled="!!move.title || (!desktop && !online)"
            @click="choose"
            @dragover.prevent="dragging = true"
            @dragleave="dragging = false"
            @drop.prevent="drop"
          >
            <img src="/upload.svg" alt="" />
            <span
              ><strong>拖入文件，或<em>点击选择</em></strong
              ><small>添加到{{ dir ? '当前目录' : '共享文件夹' }}，其他设备即可下载</small></span
            >
          </button>
          <div v-if="move.title" class="transfer">
            <div class="between">
              <span class="clip">{{ move.title }}</span><small>{{ size(move.speed) }}/s</small>
            </div>
            <progress :value="move.done" :max="move.total || 1"></progress>
          </div>
          <button v-if="notice" class="notice" @click="notice = ''">{{ notice }} <X /></button>
          <div v-if="!desktop || dir" class="path" :class="{ root: !dir }">
            <button v-if="dir" title="上一级" @click="loadFiles(dir.split('/').slice(0, -1).join('/'))">
              <ArrowUp />上一级
            </button>
            <button
              class="clip"
              :title="dir"
              @click="desktop ? desktop.Open(dir, '').catch(tell) : loadFiles('')"
            >
              <FolderOpen :size="17" /><span class="clip">{{ current }}</span>
            </button>
            <button v-if="!desktop" class="muted" aria-label="刷新目录" @click="loadFiles()">
              <RefreshCw :size="17" :class="{ spin: loading }" />
            </button>
          </div>
          <div class="fileList">
            <div v-if="!files.length" class="empty"><Folder />{{ fileError || '此目录还没有文件' }}</div>
            <div v-for="f in files" :key="f.name" class="item">
              <button class="file" :title="f.name" @click="openEntry(f)">
                <span class="tile" :class="{ folder: f.dir, pdf: /\.pdf$/i.test(f.name) }">
                  <Folder v-if="f.dir" />
                  <template v-else-if="isPhoto(f)"
                    ><Image /><img
                      :src="href(f, true)"
                      loading="lazy"
                      alt=""
                      @error="($event.target as HTMLImageElement).hidden = true"
                  /></template>
                  <FileVideo v-else-if="/\.(mp4|mov|avi|mkv)$/i.test(f.name)" />
                  <FileText v-else-if="/\.(pdf|txt|docx?|xlsx?)$/i.test(f.name)" />
                  <File v-else />
                </span>
                <span class="clip"
                  >{{ f.name
                  }}<small>{{ f.dir ? '文件夹' : size(f.size) }}　·　{{ fileTime(f.time) }}</small></span
                >
              </button>
              <button v-if="f.dir" aria-label="进入文件夹" @click="openEntry(f)"><ChevronRight /></button>
              <button
                v-else-if="desktop"
                title="在资源管理器中显示"
                @click="desktop.Open(dir, f.name).catch(tell)"
              >
                <ExternalLink :size="17" />
              </button>
              <button
                v-else-if="ios && isPhoto(f)"
                class="savePhoto"
                :aria-label="'存相册 ' + f.name"
                @click="openEntry(f)"
              >
                存相册
              </button>
              <a v-else :href="href(f)" :download="f.name" :aria-label="'下载 ' + f.name"><Download /></a>
            </div>
          </div>
        </section>
        <section class="chatPane">
          <div class="between paneTitle">
            <h2>文字互传</h2>
            <ChoicePicker
              v-if="desktop"
              v-model="target"
              class="recipient"
              label="收件设备"
              menu-id="recipients"
              :options="recipients"
              :disabled="state.devices.length < 2"
              :placeholder="state.devices.length ? '' : '暂无设备'"
            />
            <span v-else class="row muted"><Monitor />{{ state.host }}</span>
          </div>
          <div class="messages" ref="messages">
            <div v-if="!chats.length" class="empty">
              <Send />{{
                chatReady ? '发送文字或链接到对方设备' : running ? '等待设备连接' : '连接后即可互发文字'
              }}
            </div>
            <div
              v-for="(m, index) of chats"
              :key="index"
              class="message"
              :class="{ mine: m.from === state.me }"
            >
              <small>{{ m.from === state.me ? '我' : m.name }}　{{ clock(m.time) }}</small>
              <div class="row">
                <div class="bubble">{{ m.text }}</div>
                <button class="muted" title="复制消息" @click="copy(m.text)"><Copy :size="16" /></button>
              </div>
            </div>
          </div>
          <div class="composer">
            <textarea
              ref="composer"
              v-model="text"
              rows="2"
              placeholder="输入文字…"
              @focus="startChatInput"
              @blur="endChatInput"
              @keydown.ctrl.enter.prevent="send"
              @keydown.meta.enter.prevent="send"
            />
            <div class="between">
              <small><CornerDownLeft :size="13" /> Ctrl + Enter</small
              ><button class="primary" :disabled="!text.trim() || !chatReady" @click="send">
                发送 <Send :size="16" />
              </button>
            </div>
          </div>
        </section>
      </main>
    </template>
    <div v-if="pendingFolder && running" class="veil" @click.self="pendingFolder = ''">
      <form class="dialog" @submit.prevent="changeFolder">
        <div class="between">
          <h2>更换共享目录</h2>
          <button type="button" aria-label="关闭" @click="pendingFolder = ''"><X /></button>
        </div>
        <button type="button" class="field between" :title="pendingFolder" @click="pickFolder">
          <span class="clip">{{ pendingFolder }}</span><FolderOpen />
        </button>
        <small>更换后会重启共享，当前连接和消息将清空。</small>
        <button class="primary" :disabled="busy || !!move.title"><Check />更换并重启共享</button>
      </form>
    </div>
    <PhotoViewer
      v-if="photo"
      :name="photo.name"
      :src="href(photo, true)"
      :download-url="href(photo)"
      @close="photo = undefined"
    />
    <div v-if="preview" class="veil preview" @click="preview = ''">
      <button aria-label="关闭预览"><X /></button
      ><img :src="preview" alt="预览" :class="{ code: preview === state.qr }" />
    </div>
    <div v-if="fallback" class="veil" @click.self="fallback = ''">
      <div class="dialog">
        <b>长按文字复制</b
        ><textarea
          readonly
          :value="fallback"
          @focus="($event.target as HTMLTextAreaElement).select()"
        /><button class="primary" @click="fallback = ''">关闭</button>
      </div>
    </div>
    <div v-if="toast" role="status" class="toast">{{ toast }}</div>
  </div>
</template>
