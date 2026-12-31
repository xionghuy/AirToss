<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import ChoicePicker from './ChoicePicker.vue'
import PhotoViewer from './PhotoViewer.vue'
import ShareTimer from './ShareTimer.vue'
import TransferHistory from './TransferHistory.vue'
import FileMenu from './FileMenu.vue'
import VideoTile from './VideoTile.vue'
import { version } from '../package.json'
import { clipboardImages, useTransfers } from './transfers'
import {
  ChevronRight,
  ChevronDown,
  Unplug,
  Moon,
  Sun,
  Tablet,
  Users,
  Minus,
  Square,
  X,
  Copy,
  Smartphone,
  FolderOpen,
  FolderSearch,
  FolderSync,
  RefreshCw,
  Image,
  Upload,
  ArrowUp,
  Download,
  ListChecks,
  Folder,
  File,
  FileText,
  Send,
  QrCode,
  Monitor,
  Network,
  LoaderCircle,
  Check,
  LockKeyhole,
  CornerDownLeft,
} from 'lucide-vue-next'
import {
  desktop,
  ios,
  runtime,
  type Config,
  type FileTarget,
  type TransferHistory as History,
  type Entry,
  type State,
  api,
  RequestError,
  clock,
  fileTime,
  size,
  requestID,
  downloadURL,
  tagDownload,
} from './api'

const displayVersion = version.split('.').slice(0, 2).join('.')
const state = ref<State>({
  me: '',
  host: '',
  messages: [],
  devices: [],
  readOnly: false,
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
  disconnected = ref(false),
  waiting = ref(true),
  locked = ref(false),
  shell = ref<HTMLElement>(),
  pinInput = ref<HTMLInputElement>(),
  pin = ref(''),
  loginError = ref('')
const running = computed(() => !!state.value.running)
const devicesOpen = ref(false)
const disconnecting = ref('')
watch(running, on => { if (!on) devicesOpen.value = false })
async function disconnect(id: string) {
  if (!desktop || disconnecting.value) return
  disconnecting.value = id
  try {
    await desktop.Disconnect(id)
    await sync()
    if (!state.value.devices.length) devicesOpen.value = false
  } catch (e) {
    tell(e)
  } finally {
    disconnecting.value = ''
  }
}
const guestReadOnly = computed(() => !desktop && state.value.readOnly)
const guestUploadOnly = computed(() => !desktop && !!state.value.uploadOnly)
const accessMode = computed(() => state.value.uploadOnly ? 'upload' : state.value.readOnly ? 'read' : 'write')
const draining = computed(() => !desktop && !!state.value.draining)
const canAdd = computed(() => !!desktop || (online.value && !guestReadOnly.value && !draining.value))
const selectedURL = ref('')
const addresses = computed(() => state.value.addresses ?? [])
const endpoint = computed(() => addresses.value.find(a => a.url === selectedURL.value) ?? addresses.value[0])
const addressOptions = computed(() => addresses.value.map(({ url }) => ({
  id: url, name: url.slice(7, -1), icon: Network,
})))
// Safari already asks before saving. Keep file details inline on iOS.
const useDownloadDialog = !desktop && !ios && /Android|Mobi/i.test(navigator.userAgent)
const expandedFile = ref('')
const downloadDialog = ref<HTMLDialogElement>()
const pendingDownload = ref<Entry & { url: string }>()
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
const qrImage = ref<HTMLImageElement>()
const qrAction = ref<HTMLButtonElement>()
const qrMenu = ref<{ x: number; y: number }>()
watch(preview, () => { qrMenu.value = undefined })
function openQrMenu(event: MouseEvent) {
  qrMenu.value = { x: event.clientX, y: event.clientY }
  nextTick(() => qrAction.value?.focus({ preventScroll: true }))
}
function dismissPreview() {
  if (qrMenu.value) qrMenu.value = undefined
  else preview.value = ''
}
async function copyQr() {
  qrMenu.value = undefined
  const image = qrImage.value
  if (!image || preview.value !== endpoint.value?.qr) return
  try {
    if (!image.naturalWidth) throw Error()
    // accessPoint renders 10 pixels per module without a border. Restore the
    // four-module quiet zone for scanning on arbitrary backgrounds.
    const margin = 40
    const canvas = document.createElement('canvas')
    const code = state.value.code
    const pinHeight = 64
    canvas.width = image.naturalWidth + 2 * margin
    canvas.height = canvas.width + (code ? pinHeight : 0)
    const ctx = canvas.getContext('2d')!
    ctx.fillStyle = '#fff'
    ctx.fillRect(0, 0, canvas.width, canvas.height)
    ctx.drawImage(image, margin, margin)
    if (code) {
      ctx.fillStyle = '#ebf3ff'
      ctx.fillRect(0, canvas.width, canvas.width, pinHeight)
      ctx.fillStyle = '#174db6'
      ctx.font = '600 30px "Segoe UI", sans-serif'
      ctx.textAlign = 'center'
      ctx.textBaseline = 'middle'
      ctx.fillText(`PIN  ${code}`, canvas.width / 2, canvas.width + pinHeight / 2)
    }
    const png = new Promise<Blob>((resolve, reject) => {
      canvas.toBlob(blob => blob ? resolve(blob) : reject(Error()), 'image/png')
    })
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': png })])
    tell('二维码已复制')
  } catch {
    tell('二维码复制失败，请重试')
  }
}
watch(canAdd, allowed => {
  if (!allowed) dragging.value = false
})
watch(endpoint, (next, previous) => {
  if (previous && preview.value === previous.qr) preview.value = next?.qr ?? ''
  if (selectedURL.value && selectedURL.value !== next?.url) selectedURL.value = ''
})
const toast = ref(''),
  fallback = ref('')
const { move, eta, progress, notice, dismiss, transfer, space, clearSpace, result, confirming, cancelling, cancelTransfer } =
  useTransfers(tell, () => void connect(), guestReadOnly, markNew, draining, guestUploadOnly)
watch(draining, value => {
  if (value) {
    cancelBatch()
    pendingDownload.value = undefined
    downloadDialog.value?.close()
    photo.value = undefined
    clearSpace()
  } else if (!desktop && online.value) refreshFiles()
})
const batch = ref(false), checked = ref<string[]>([]), packing = ref(false)
const selectedNames = computed(() => new Set(checked.value))
const selectedBytes = computed(() => files.value.reduce((sum, f) =>
  sum + (!f.dir && selectedNames.value.has(f.name) ? f.size : 0), 0))
const photos = computed(() => files.value.filter(isPhoto))
const photoIndex = computed(() => photos.value.findIndex(f => f.name === photo.value?.name))
function stepPhoto(delta: number) {
  const next = photos.value[photoIndex.value + delta]
  if (next) photo.value = next
}
const downloadable = computed(() => files.value.filter(f => !f.dir).map(f => f.name))
const sending = ref(false)
let lastAttempt: { text: string; target: string; id: string } | undefined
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
  { id: 'random', name: '随机生成', hint: '每次开启共享时更新', caption: '随机 PIN 码' },
  { id: 'fixed', name: '固定密码', hint: '始终为 0000', caption: '固定 PIN 码' },
  { id: 'none', name: '无需 PIN 码' },
] as const
const accessModes = [
  { id: 'write', name: '可读写', hint: '允许上传和下载' },
  { id: 'read', name: '仅只读', hint: '仅可浏览和下载' },
  { id: 'upload', name: '仅上传', hint: '不可浏览和下载' },
] as const
const current = computed(() => dir.value.split('/').pop() || '共享文件')
let timer: number,
  request = 0,
  refreshId = 0,
  stateTimer: number,
  filesPending = false,
  socket: WebSocket | undefined,
  retry: number

watch(() => state.value.visitorsUnsaved, failed => {
  if (failed) tell('无法保存访客记录，重启后可能分配新目录')
})
const fileMenu = ref<InstanceType<typeof FileMenu>>()
const locateTarget = ref<FileTarget>()
const highlights = ref(new Set<string>())
const highlightTimers = new Map<string, number>()
function markNew(path: string) {
  const parts = path.split('/')
  let key = ''
  for (const part of parts) {
    key = key ? `${key}/${part}` : part
    const item = key
    highlights.value.add(item)
    clearTimeout(highlightTimers.get(item))
    highlightTimers.set(item, window.setTimeout(() => {
      highlights.value.delete(item)
      highlightTimers.delete(item)
    }, 5000))
  }
}
function resetMarks() {
  highlightTimers.forEach(timer => clearTimeout(timer))
  highlightTimers.clear()
  highlights.value.clear()
  locateTarget.value = undefined
  listed = false
}
let listed = false
const entryPath = (name: string) => dir.value ? `${dir.value}/${name}` : name
function onSaved(file: History['items'][number]) {
  if (file.result === '已保存') markNew([file.dir, file.name].filter(Boolean).join('/'))
  else if (file.kind === '上传' && file.result === '已跳过重复') tell(`已跳过重复文件：${file.name}`, file)
}
async function locateDuplicate() {
  const file = locateTarget.value
  if (!file) return
  toast.value = ''
  try {
    if (desktop) await desktop.FileAction(file, 'locate', '')
    else {
      if (guestUploadOnly.value) return
      tab.value = 'files'
      await loadFiles(file.dir || '')
      if (dir.value !== (file.dir || '') || !files.value.some(item => item.name === file.name && !item.dir)) {
        return tell('原文件已移动或删除')
      }
      markNew(entryPath(file.name))
      await nextTick()
      document.querySelector(`.fileList .file[title="${CSS.escape(file.name)}"]`)?.scrollIntoView({ block: 'center' })
    }
  } catch (e) { tell(e) }
}
function tell(value: unknown, file?: FileTarget) {
  locateTarget.value = desktop && !file?.fileID ? undefined : file
  toast.value = value instanceof Error ? value.message : String(value)
  clearTimeout(timer)
  timer = window.setTimeout(() => (toast.value = ''), locateTarget.value ? 6500 : 3600)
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
watch(guestUploadOnly, hidden => {
  if (!hidden) {
    if (online.value) refreshFiles()
    return
  }
  ++request
  filesPending = loading.value = false
  resetMarks()
  toast.value = ''
  files.value = []
  dir.value = preview.value = fileError.value = ''
  photo.value = pendingDownload.value = undefined
  downloadDialog.value?.close()
  cancelBatch()
  dismiss()
}, { flush: 'sync' })
async function loadFiles(path = dir.value) {
  if (guestUploadOnly.value || draining.value) return
  const id = ++request
  loading.value = true
  try {
    const items = desktop
      ? await desktop.Files(path)
      : await api<Entry[]>('files?' + new URLSearchParams({ dir: path }))
    if (id !== request) return
    if (path !== dir.value) cancelBatch()
    else if (listed && !fileError.value) {
      const known = new Set(files.value.map(f => f.name))
      for (const file of items) if (!known.has(file.name)) markNew(entryPath(file.name))
    }
    listed = true
    files.value = items
    if (photo.value) photo.value = photos.value.find(f => f.name === photo.value?.name)
    if (checked.value.length) {
      const available = new Set(downloadable.value)
      checked.value = checked.value.filter(name => available.has(name))
    }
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
      cancelBatch()
    }
  } finally {
    if (id === request) {
      loading.value = false
      if (filesPending) refreshFiles()
    }
  }
}
watch([dir, batch, tab, online, locked], () => { expandedFile.value = '' })
watch([files, dir, online, locked], ([items, path, connected, needsPin], [, previousPath]) => {
  const file = pendingDownload.value
  if (!file) return
  if (!connected || needsPin || path !== previousPath || !items.some(item =>
    !item.dir && item.name === file.name && item.size === file.size && item.time === file.time
  )) downloadDialog.value?.close()
})
function refreshFiles() {
  if (guestUploadOnly.value || draining.value) return
  filesPending = loading.value || !!move.value.title || (!desktop && document.hidden)
  if (!filesPending) void loadFiles()
}
watch(() => move.value.title, title => {
  if (!title && filesPending) refreshFiles()
})
function cancelBatch() {
  batch.value = false
  checked.value = []
}
function toggleFile(name: string) {
  if (checked.value.includes(name)) checked.value = checked.value.filter(n => n !== name)
  else checked.value.push(name)
}
async function downloadArchive(folder?: string) {
  if (draining.value || (!folder && !checked.value.length) || packing.value) return
  packing.value = true
  try {
    const names = folder ? undefined : [...checked.value]
    const id = await api<string>('archive', { dir: dir.value, names, folder })
    if (guestUploadOnly.value || draining.value) return
    const link = document.createElement('a')
    link.href = '/api/archive?' + new URLSearchParams({ id })
    link.download = folder ? `${folder}.zip` : 'AirToss.zip'
    document.body.append(link)
    link.click()
    link.remove()
    if (!folder) cancelBatch()
  } catch (e) {
    tell(e)
  } finally {
    packing.value = false
  }
}
async function sync() {
  clearTimeout(stateTimer)
  const id = ++refreshId
  const latest = desktop ? await desktop.State() : await api<State>('state')
  if (id !== refreshId) return
  if (desktop) {
    if (!latest.running) pendingFolder.value = ''
    if (latest.devices.length === 1) target.value = latest.devices[0].id
    else if (target.value !== 'all' && !latest.devices.some((x) => x.id === target.value))
      target.value = 'all'
  }
  state.value = latest
}
function queueState() {
  clearTimeout(stateTimer)
  stateTimer = window.setTimeout(() => sync().catch(e => desktop ? tell(e) : socket?.close()), 55)
}
function reload() {
  refreshFiles()
  void sync().catch(tell)
}
function hostDisconnected() {
  clearTimeout(retry)
  clearTimeout(stateTimer)
  ++refreshId
  ++request
  if (socket) {
    socket.onclose = null
    socket.close()
    socket = undefined
  }
  online.value = waiting.value = locked.value = loading.value = filesPending = false
  resetMarks()
  toast.value = ''
  disconnected.value = true
  preview.value = fallback.value = dir.value = text.value = pin.value = ''
  photo.value = undefined
  state.value.messages = []
  files.value = []
  cancelBatch()
}
function suspend(event?: CloseEvent) {
  if (event?.code === 4001 || disconnected.value) return hostDisconnected()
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
  window.removeEventListener('paste', paste)
  clearTimeout(stateTimer)
  clearTimeout(retry)
  clearTimeout(timer)
  resetMarks()
  stopFitting?.()
  stopRestoring?.()
  window.visualViewport?.removeEventListener('resize', checkChatKeyboard)
})
let connecting = false
async function connect(code = '', manual = false) {
  if (connecting || desktop || (disconnected.value && !manual)) return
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
      if (!(e instanceof RequestError && (e.status === 401 || (e.status === 410 && (manual || locked.value))))) throw e
      await api('login', { pin: code })
      await sync()
    }
    disconnected.value = false
    if (locked.value) {
      pinInput.value?.blur()
      locked.value = false
      void nextTick(restoreAfterKeyboard)
    }
    loginError.value = ''
    pin.value = ''
    socket = new WebSocket('ws://' + location.host + '/api/live')
    socket.onopen = () => {
      online.value = true
      refreshFiles()
    }
    socket.onmessage = event => event?.data === 'files' ? refreshFiles() : queueState()
    socket.onclose = suspend
  } catch (e) {
    if (e instanceof RequestError && e.status === 410) hostDisconnected()
    else if (e instanceof RequestError && [401, 429].includes(e.status)) {
      disconnected.value = false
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
async function chooseDuration(minutes: number) {
  const cfg = state.value.config
  if (!desktop || !cfg || busy.value || minutes === (cfg.temporary ? cfg.minutes : 0)) return
  busy.value = true
  try {
    await desktop.SetTemporary(minutes !== 0, minutes || cfg.minutes || 30)
    await sync()
  } catch (e) {
    tell(e)
  } finally {
    busy.value = false
  }
}
const expiring = ref(0)
watch(() => state.value.expires, end => {
  expiring.value = end && end > Date.now() && end - Date.now() <= 60000 ? end : 0
})
async function extendSharing() {
  const deadline = state.value.draining ? state.value.expires : expiring.value
  if (!desktop || busy.value || !deadline) return
  busy.value = true
  try {
    await desktop.ExtendSharing(deadline)
    await sync()
    tell('本次共享已延长 30 分钟')
  } catch (e) {
    tell(e)
    queueState()
  } finally {
    busy.value = false
  }
}
async function chooseAccess(mode: 'read' | 'write' | 'upload') {
  if (!desktop || busy.value || accessMode.value === mode) return
  busy.value = true
  try {
    await desktop.SetAccess(mode)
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
    resetMarks()
    dismiss()
    cancelBatch()
    dir.value = ''
    pendingFolder.value = ''
    target.value = 'all'
    clearSpace()
    if (restart) await desktop.Start()
    tell('共享目录已更换')
  } catch (e) {
    pendingFolder.value = ''
    tell(e)
  } finally {
    await sync()
    await loadFiles()
    busy.value = false
  }
}
async function choose() {
  if (!canAdd.value) return
  if (!desktop) {
    fileInput.value?.click()
    return
  }
  if (selecting.value || move.value.title) return
  selecting.value = true
  try {
    const paths = await desktop.PickFiles()
    if (paths?.length) await transfer(dir.value, paths)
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
  if (canAdd.value) void transfer(dir.value, items)
}
function drop(e: DragEvent) {
  dragging.value = false
  if (!desktop && canAdd.value && e.dataTransfer) void transfer(dir.value, e.dataTransfer)
}
function pasteBlocked() {
  return waiting.value || locked.value || busy.value || selecting.value || pendingFolder.value ||
    pendingDownload.value || preview.value || photo.value || fallback.value || !canAdd.value
}
// WebView2 may omit files or whole folders from the DOM paste event. Start
// the native read on Ctrl+V, letting ordinary text and screenshot paste run.
let pendingFiles: Promise<string[] | null> | undefined
function pastePaths(e: KeyboardEvent) {
  if (!desktop || !e.isTrusted || !e.ctrlKey || e.altKey || e.key.toLowerCase() !== 'v' || e.repeat ||
      pendingFiles || pasteBlocked() || e.target instanceof HTMLTextAreaElement || e.target instanceof HTMLInputElement) return
  const dest = dir.value
  pendingFiles = desktop.ClipboardFiles().catch(err => { tell(err); return null })
  void pendingFiles.then(paths => {
    if (!paths?.length || pasteBlocked() || dest !== dir.value) return
    if (move.value.title) return tell('请等待当前传输完成后再粘贴')
    void transfer(dest, paths)
  }).finally(() => { pendingFiles = undefined })
}
async function paste(e: ClipboardEvent) {
  if (!e.clipboardData?.files.length || pasteBlocked()) return
  if (e.target instanceof HTMLTextAreaElement || e.target instanceof HTMLInputElement) return
  const images = clipboardImages(e.clipboardData.files)
  if (!images.length && !desktop) return
  e.preventDefault()
  const dest = dir.value
  const pending = pendingFiles
  const paths = desktop && e.isTrusted ? await (pending ?? desktop.ClipboardFiles().catch(tell)) : null
  if (pending && paths?.length) return
  if (pasteBlocked() || dest !== dir.value) return
  if (move.value.title) return tell('请等待当前传输完成后再粘贴')
  if (paths?.length) void transfer(dest, paths)
  else if (images.length) void transfer(dest, images)
}
function href(f: Entry, inline: boolean | 'thumb' = false) {
  return (
    '/api/file?' +
    new URLSearchParams({ dir: dir.value, name: f.name, preview: inline === true ? '1' : '0',
      thumb: inline === 'thumb' ? '1' : '0', v: `${f.time}-${f.size}` })
  )
}
function isPhoto(f: Entry) {
  return f.image || (ios && !f.dir && /\.hei[cf]$/i.test(f.name))
}
function openEntry(f: Entry) {
  if (batch.value && !f.dir) toggleFile(f.name)
  else if (f.dir) void loadFiles([dir.value, f.name].filter(Boolean).join('/'))
  else if (!desktop && isPhoto(f)) photo.value = f
  else if (f.image) preview.value = href(f, true)
  else if (desktop) desktop.Open(dir.value, f.name).catch(tell)
  else if (ios) expandedFile.value = expandedFile.value === f.name ? '' : f.name
  else if (useDownloadDialog) {
    // Native download managers may capture the link before the click handler runs.
    pendingDownload.value = { ...f, url: downloadURL(href(f)) }
    nextTick(() => downloadDialog.value?.showModal())
  } else location.assign(downloadURL(href(f)))
}
async function send() {
  const value = text.value
  if (!value.trim() || !chatReady.value || sending.value) return
  sending.value = true
  const to = target.value
  const beforeSend = refreshId
  try {
    if (lastAttempt?.text !== value || lastAttempt.target !== to)
      lastAttempt = { text: value, target: to, id: requestID() }
    const id = lastAttempt.id
    if (desktop) await desktop.Send(to, value, id)
    else await api('message', { text: value, id })
    lastAttempt = undefined
    if (text.value === value) {
      text.value = ''
      if (ios) composer.value?.blur()
    }
    // The WebSocket or native event may have already refreshed the chat
    // while a slow HTTP acknowledgement was on its way back.
    if (refreshId === beforeSend) queueState()
  } catch (e) {
    tell(e)
  } finally {
    sending.value = false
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
  window.addEventListener('paste', paste)
  window.addEventListener('keydown', (e) => {
    pastePaths(e)
    if (e.key === 'Escape') {
      fileMenu.value?.close()
      devicesOpen.value = false
      pendingFolder.value = ''
      photo.value = undefined
      dismissPreview()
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
          e.target.closest('.fileList, .messages, textarea, [role="listbox"], .dialog, .panelScroll')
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
    runtime.EventsOn('sync', queueState)
    runtime.EventsOn('files', refreshFiles)
    runtime.EventsOn('saved', onSaved)
    runtime.EventsOn('received', (msg: string) => { if (!toast.value || !locateTarget.value) tell(msg) })
    runtime.EventsOn('trayError', tell)
    runtime.EventsOn('expiring', (deadline: number) => {
      if (deadline === state.value.expires && deadline > Date.now()) expiring.value = deadline
    })
    runtime.EventsOn('expired', () => {
      expiring.value = 0
      queueState()
      tell('临时共享已到期，连接已关闭')
    })
    runtime.EventsOn('progress', progress)
    runtime.OnFileDrop((_x, _y, paths) => {
      if (!pendingFolder.value && !preview.value && !busy.value) void transfer(dir.value, paths)
    }, true)
    try {
      await Promise.all([sync(), loadFiles()])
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
      if (!document.hidden && !locked.value && !disconnected.value) {
        markChatRead()
        if (socket?.readyState === WebSocket.OPEN) {
          if (filesPending) refreshFiles()
          queueState()
        }
        else void connect()
      }
    })
  }
})
</script>

<template>
  <div ref="shell" class="shell" :class="desktop ? 'desktop' : 'guest'">
    <header class="between" @dblclick.self="desktop && runtime.WindowToggleMaximise()">
      <div class="brand"><img src="/logo.svg" alt="" />AirToss<small>v{{ displayVersion }}</small></div>
      <div v-if="desktop" class="row tools">
        <button :title="themeLabel" :aria-label="themeLabel" :disabled="waiting || busy" @click="toggleTheme">
          <Sun v-if="state.dark" /><Moon v-else />
        </button>
        <button aria-label="最小化" @click="runtime.WindowMinimise"><Minus /></button>
        <button aria-label="最大化或还原" @click="runtime.WindowToggleMaximise"><Square :size="15" /></button>
        <button aria-label="关闭到托盘" title="关闭到托盘" @click="runtime.Quit"><X /></button>
      </div>
      <span v-else class="status" :class="{ on: online }">{{
        online ? '已连接' : disconnected ? '已断开' : locked ? '等待验证' : '连接中'
      }}</span>
    </header>
    <div v-if="waiting" class="empty grow"><LoaderCircle class="spin" />正在连接…</div>
    <div v-else-if="disconnected" class="login">
      <Unplug />
      <h2>电脑已断开此设备</h2>
      <button class="primary" @click="connect('', true)">重新连接</button>
    </div>
    <form v-else-if="locked" class="login" @submit.prevent="connect(pin)">
      <LockKeyhole />
      <h2>输入连接 PIN 码</h2>
      <p>请输入电脑二维码下方的 4 位数字</p>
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
          <div class="row serviceStatus">
            <b class="status" :class="{ on: !!endpoint }">{{
              state.draining ? '共享已到期' : running ? endpoint ? '共享已开启' : '等待网络' : '尚未开启共享'
            }}</b><i />
            <div v-if="endpoint" class="connected">
              <button class="row" title="管理在线设备" :aria-expanded="devicesOpen" :disabled="!state.devices.length"
                @click="devicesOpen = !devicesOpen">
                <Smartphone :size="16" /><span class="clip">{{
                !state.devices.length
                  ? '等待设备连接'
                  : state.devices.length === 1
                    ? state.devices[0].name + ' 已连接'
                    : state.devices.length + ' 台设备在线'
                }}</span><ChevronDown v-if="state.devices.length" :size="14" />
              </button>
              <template v-if="devicesOpen">
                <div class="panelBackdrop" @click="devicesOpen = false"></div>
                <div class="panel devicePanel">
                  <div class="between"><b>在线设备 · {{ state.devices.length }}</b>
                    <button aria-label="关闭设备列表" @click="devicesOpen = false"><X :size="16" /></button>
                  </div>
                  <div class="panelScroll">
                    <div v-for="(device, i) in state.devices" :key="device.id" class="row panelItem">
                      <component :is="recipients[i+1].icon" />
                      <span class="grow">{{ device.name }}<small>{{ device.ip }}</small></span>
                      <button :disabled="!!disconnecting" :aria-label="'断开 ' + device.name"
                        @click="disconnect(device.id)">断开</button>
                    </div>
                    <small v-if="!state.devices.length">暂无在线设备</small>
                  </div>
                </div>
              </template>
            </div>
            <span v-else class="clip" :title="state.networkIssue">{{
              state.networkIssue || '开启后，局域网设备可访问共享目录'
            }}</span>
            <TransferHistory v-if="running" :draining="state.draining" @extend="extendSharing" @tell="tell" />
            <ChoicePicker
              v-if="addresses.length > 1"
              class="networkPicker"
              label="切换访问地址"
              menu-id="network-addresses"
              :options="addressOptions"
              :model-value="endpoint.url"
              :placeholder="`切换地址 · ${addresses.length} 个可用`"
              @update:model-value="selectedURL = $event"
            />
            <span v-if="endpoint && state.networkIssue" class="clip" :title="state.networkIssue">部分地址不可用</span>
          </div>
          <button v-if="endpoint" class="address" title="复制访问地址" @click="copy(endpoint.url)">
            {{ endpoint.url.slice(7, -1) }}<Copy />
          </button>
          <div v-else class="address stopped clip" :title="state.host">{{ state.host }}</div>
          <div class="row controls">
            <button :disabled="busy" :class="running ? 'outline' : 'primary'" @click="service">
              {{ running ? '停止共享' : '开启共享' }}
            </button>
            <ShareTimer
              v-if="state.config"
              :config="state.config"
              :expires="state.expires"
              :busy="busy"
              @change="chooseDuration"
            />
            <ChoicePicker
              class="accessMode"
              label="共享权限"
              menu-id="access-modes"
              :options="accessModes"
              :model-value="accessMode"
              :disabled="busy"
              @update:model-value="chooseAccess"
            />
          </div>
        </div>
        <div class="scanCard" :class="{ withPin: !running || state.code }">
          <button v-if="endpoint" class="qr" title="放大二维码" @click="preview = endpoint.qr">
            <img :src="endpoint.qr" alt="扫码访问共享目录" />
          </button>
          <div v-else-if="running" class="qr idle"><QrCode /><span>自动重连中</span></div>
          <button v-else class="qr idle" @click="service" :disabled="busy">
            <QrCode /><span>开启后扫码</span>
          </button>
          <ChoicePicker
            v-if="!running && state.config"
            class="pinMode"
            label="PIN 码模式"
            menu-id="pin-modes"
            :options="pinModes"
            :model-value="state.config.pinMode"
            :disabled="busy"
            @update:model-value="choosePIN"
          />
          <div v-else-if="state.code" class="pin">PIN <strong>{{ state.code }}</strong></div>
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
        <input ref="fileInput" hidden type="file" multiple :disabled="!canAdd" @change="selected" />
        <nav>
          <button :class="{ active: tab === 'files' }" @click="tab = 'files'">共享文件</button>
          <button :class="{ active: tab === 'chat' }" @click="tab = 'chat'">
            文字互传<i v-if="unread" class="unread" />
          </button>
          <button class="muted" aria-label="刷新" @click="reload">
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
          <div v-else-if="batch" class="between batchBar">
            <button @click="cancelBatch">取消</button>
            <button @click="checked = checked.length === downloadable.length ? [] : [...downloadable]">
              {{ checked.length === downloadable.length ? '取消全选' : '全选' }}
            </button>
            <button class="primary" :disabled="packing || !checked.length || !online" @click="downloadArchive()">
              <Download :size="16" />下载 ZIP
            </button>
          </div>
          <div v-else class="between guestActions">
            <h2>共享文件</h2>
            <button class="primary mobileUpload" :class="{ readOnly: guestReadOnly }" :disabled="!canAdd || !!move.title" @click="choose">
              <template v-if="draining">共享已到期</template>
              <template v-else-if="guestReadOnly"><LockKeyhole :size="17" />上传文件（只读）</template>
              <template v-else-if="move.title"><LoaderCircle class="spin" />正在上传</template>
              <template v-else><Upload :size="19" />上传文件</template>
            </button>
            <button v-if="!guestUploadOnly && !draining" class="selectFiles" :disabled="!downloadable.length || !!move.title" @click="batch = true">
              <ListChecks :size="18" />批量下载
            </button>
          </div>
          <small v-if="batch" class="batchSummary" role="status">已选 {{ checked.length }} 项，共 {{ size(selectedBytes) }}</small>
          <button
            v-if="!batch && !draining && !space && !move.title"
            class="drop"
            :class="{ over: dragging, readOnly: guestReadOnly }"
            :disabled="!!move.title || !canAdd"
            @click="choose"
            @dragover.prevent="dragging = canAdd"
            @dragleave="dragging = false"
            @drop.prevent="drop"
          >
            <template v-if="guestReadOnly"><LockKeyhole />只读共享，无法上传文件</template>
            <template v-else>
              <img src="/upload.svg" alt="" />
              <span
                ><strong>拖入文件或文件夹，或<em>点击选择</em></strong
                ><small>Ctrl + V 粘贴{{ desktop ? '文件或' : '' }}截图到{{ dir ? '当前目录' : '共享文件夹' }}</small></span
              >
            </template>
          </button>
          <div v-if="draining" class="spaceWarning" role="status">共享时间已到，当前文件传完后将断开连接。暂不接受新任务。</div>
          <section v-if="space && !move.title" class="spaceWarning" role="alert">
            <div class="between"><b>电脑磁盘空间不足</b><button aria-label="取消本次上传" @click="clearSpace"><X :size="17" /></button></div>
            <div>还需写入 {{ size(space.need) }}，可用 {{ size(space.free) }}，还差 {{ size(space.need - space.free) }}。</div>
            <div class="row spaceActions">
              <button :disabled="!canAdd" @click="transfer(dir)">重新检查并上传</button>
              <button :disabled="!canAdd" @click="clearSpace(); choose()">重选文件</button>
            </div>
          </section>
          <div v-if="move.title" class="transfer">
            <div class="between">
              <span class="clip">{{ move.title }}</span>
              <strong v-if="move.total">{{ Math.floor(100 * move.done / move.total) }}%</strong>
              <button class="cancelTransfer" :disabled="cancelling" @click="confirming = true">{{ cancelling ? '取消中…' : desktop ? '取消导入' : '取消上传' }}</button>
            </div>
            <progress aria-label="整批传输进度" :value="move.done" :max="move.total || 1"></progress>
            <div v-if="move.total" class="between">
              <small>{{ size(move.done) }} / {{ size(move.total) }}</small>
              <small>{{ size(move.speed) }}/s · {{ eta }}</small>
            </div>
          </div>
          <div v-if="result && !move.title && !space" class="batchResult" role="status">
            <div class="between">
              <b>{{ result.cancelled ? '已取消传输，已保存的文件会保留' : '本批传输结束' }}</b>
              <button v-if="!notice" aria-label="关闭传输结果" @click="dismiss"><X :size="16" /></button>
            </div>
            <div class="resultCounts">
              <span>{{ result.hidden || guestUploadOnly ? '已接收' : '已保存' }} <b>{{ result.saved + (result.hidden || guestUploadOnly ? result.duplicates : 0) }}</b></span>
              <span v-if="!result.hidden && !guestUploadOnly">跳过重复 <b>{{ result.duplicates }}</b></span>
              <span :class="{ warn: result.errors }">失败 <b>{{ result.errors }}</b></span>
            </div>
          </div>
          <div v-if="notice && !space && !move.title" class="notice row" role="alert">
            <span :title="notice">{{ notice }}</span>
            <button :disabled="!!move.title || !canAdd" @click="transfer(dir)">重试失败项</button>
            <button aria-label="清除失败记录" :disabled="!!move.title" @click="dismiss"><X :size="16" /></button>
          </div>
          <div v-if="!draining && !guestUploadOnly && (!desktop || dir)" class="path" :class="{ root: !dir }">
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
          <div v-if="draining" class="grow"></div>
          <div v-else-if="guestUploadOnly" class="empty inbox">
            <Upload />
            <strong>仅上传</strong>
            <small>文件将发送到电脑，共享目录不可见。</small>
          </div>
          <div v-else class="fileList">
            <div v-if="!files.length" class="empty"><Folder />{{ fileError || '此目录还没有文件' }}</div>
            <div v-for="f in files" :key="entryPath(f.name)" class="item"
              :class="{ chosen: selectedNames.has(f.name), fresh: highlights.has(entryPath(f.name)) }"
              @contextmenu="desktop && !f.dir && fileMenu?.show($event, dir, f.name)">
              <button
                class="file"
                :title="f.name"
                :aria-expanded="ios && !batch && !f.dir && !isPhoto(f) ? expandedFile === f.name : undefined"
                @click="openEntry(f)"
              >
                <span class="tile" :class="{ folder: f.dir, pdf: /\.pdf$/i.test(f.name) }">
                  <Folder v-if="f.dir" />
                  <template v-else-if="isPhoto(f)"
                    ><Image /><img
                      :key="href(f, 'thumb')"
                      :src="href(f, 'thumb')"
                      loading="lazy"
                      alt=""
                      @error="($event.target as HTMLImageElement).hidden = true"
                  /></template>
                  <VideoTile v-else-if="/\.(mp4|m4v|mov|avi|mkv|webm|wmv|3gp|mpg|mpeg)$/i.test(f.name)"
                    :key="href(f, 'thumb')" :src="href(f, 'thumb')" />
                  <FileText v-else-if="/\.(pdf|txt|docx?|xlsx?)$/i.test(f.name)" />
                  <File v-else />
                </span>
                <span class="clip"
                  >{{ f.name }}
                  <small v-if="expandedFile === f.name">{{ size(f.size) }} · {{ new Date(f.time).toLocaleString('zh-CN', { hour12: false }) }}</small>
                  <small v-else>{{ f.dir ? '文件夹' : size(f.size) }}　·　{{ fileTime(f.time) }}</small></span
                >
              </button>
              <button
                v-if="f.dir && !desktop && !batch"
                title="下载整个文件夹（ZIP）"
                :aria-label="'下载文件夹 ' + f.name"
                :disabled="packing || !online"
                @click="downloadArchive(f.name)"
              ><Download /></button>
              <button v-else-if="f.dir" aria-label="进入文件夹" @click="openEntry(f)"><ChevronRight /></button>
              <label v-else-if="batch" class="checkFile">
                <input v-model="checked" type="checkbox" :value="f.name" :aria-label="'选择 ' + f.name" />
              </label>
              <button
                v-else-if="desktop"
                title="在资源管理器中定位文件"
                :aria-label="'定位文件 ' + f.name"
                @click="desktop.Open(dir, f.name).catch(tell)"
              >
                <FolderSearch :size="20" />
              </button>
              <button
                v-else-if="ios && isPhoto(f)"
                class="savePhoto"
                :aria-label="'存相册 ' + f.name"
                @click="openEntry(f)"
              >
                存相册
              </button>
              <button v-else-if="useDownloadDialog && !f.image" :aria-label="'下载 ' + f.name" @click="openEntry(f)">
                <Download />
              </button>
              <a
                v-else
                :class="{ savePhoto: expandedFile === f.name }"
                :href="href(f)"
                :download="f.name"
                @click="tagDownload"
                :aria-label="'下载 ' + f.name"
              >
                <template v-if="expandedFile === f.name">下载</template>
                <Download v-else />
              </a>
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
              ><button class="primary" :disabled="sending || !text.trim() || !chatReady" @click="send">
                发送 <LoaderCircle v-if="sending" class="spin" :size="16" /><Send v-else :size="16" />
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
    <dialog
      v-if="useDownloadDialog"
      ref="downloadDialog"
      class="downloadDialog"
      aria-labelledby="downloadTitle"
      @close="pendingDownload = undefined"
      @click.self="downloadDialog?.close()"
    >
      <div v-if="pendingDownload" class="dialog">
        <h2 id="downloadTitle">下载文件</h2>
        <div class="fileDetails">
          {{ pendingDownload.name }}
          <small>{{ size(pendingDownload.size) }} · {{ fileTime(pendingDownload.time) }}</small>
        </div>
        <div class="row">
          <button autofocus class="outline grow" @click="downloadDialog?.close()">取消</button>
          <a
            class="primary grow"
            :href="pendingDownload.url"
            :download="pendingDownload.name"
            @click="downloadDialog?.close()"
          ><Download :size="16" />下载</a>
        </div>
      </div>
    </dialog>
    <PhotoViewer
      v-if="photo"
      :key="href(photo, true)"
      :ios="ios"
      :index="photoIndex"
      :count="photos.length"
      @step="stepPhoto"
      :name="photo.name"
      :src="href(photo, true)"
      :download-url="href(photo)"
      @close="photo = undefined"
    />
    <div v-if="preview" class="veil preview" @click="dismissPreview" @contextmenu="qrMenu = undefined">
      <button aria-label="关闭预览" @click.stop="preview = ''"><X /></button>
      <div v-if="preview === endpoint?.qr" class="zoomCode">
        <img ref="qrImage" :src="preview" alt="扫码访问共享目录" @contextmenu.prevent.stop="openQrMenu" />
        <div v-if="state.code" class="pin">PIN <strong>{{ state.code }}</strong></div>
      </div>
      <img v-else :src="preview" alt="预览" />
      <div
        v-if="qrMenu"
        class="qrMenu"
        role="menu"
        aria-label="二维码"
        :style="{ '--x': `${qrMenu.x}px`, '--y': `${qrMenu.y}px` }"
        @click.stop
        @contextmenu.prevent.stop
      >
        <button ref="qrAction" role="menuitem" @click="copyQr"><Copy :size="16" />复制二维码</button>
      </div>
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
    <div v-if="confirming && move.title" class="confirmTransfer" @click.self="confirming = false" @keydown.esc="confirming = false">
      <section role="alertdialog" aria-labelledby="cancelTitle">
        <h2 id="cancelTitle">取消这次{{ desktop ? '导入' : '上传' }}？</h2>
        <p>已保存的文件会保留。未传完的部分将被清除，排队中的任务也会取消。</p>
        <div class="between"><button class="outline" @click="cancelTransfer">确认取消</button><button class="primary" @click="confirming = false">继续{{ desktop ? '导入' : '上传' }}</button></div>
      </section>
    </div>
    <div v-if="desktop && (state.draining || (expiring && expiring === state.expires))" class="toast expiryNotice row" role="alert">
      <span>{{ state.draining ? '共享已到期，当前传输完成后自动停止' : '共享将在 1 分钟内到期' }}</span>
      <button :disabled="busy" @click="extendSharing">延长 30 分钟</button>
      <button v-if="!state.draining" aria-label="关闭到期提醒" @click="expiring = 0"><X :size="16" /></button>
    </div>
    <FileMenu v-if="desktop" ref="fileMenu" @tell="tell" @copy="copy" @changed="refreshFiles" />
    <div v-if="toast" role="status" class="toast" :class="{ locateToast: locateTarget }">
      <span>{{ toast }}</span>
      <button v-if="locateTarget" @click="locateDuplicate">定位文件</button>
    </div>
  </div>
</template>
