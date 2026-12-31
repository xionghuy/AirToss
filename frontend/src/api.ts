export type Config = {
  folder: string
  pinMode: 'none' | 'random' | 'fixed'
  readOnly: boolean
  uploadOnly?: boolean
  temporary: boolean
  minutes: number
}
export type ImportItem = { source: string; dir: string; folder: boolean; size: number; error?: string }
export type Entry = { name: string; dir: boolean; size: number; time: number; image: boolean }
type Device = { id: string; name: string; ip: string }
export type TransferHistory = {
  items: { dir?: string; fileID?: string; kind: string; name: string; bytes: number; total?: number; time: number; peer: string; result: string }[]
  unsaved: boolean
}
export type Space = { need: number; free: number; volume?: string; total?: number; peer?: string }
export type ActivityState = {
  tasks: { name: string; peer: string; kind: string; bytes: number; total: number; speed: number }[]
  space?: Space
  awake: boolean
}
export type State = {
  draining?: boolean
  me: string
  dark: boolean
  readOnly: boolean
  uploadOnly?: boolean
  host: string
  devices: Device[]
  messages: { from: string; to: string; name: string; text: string; time: number }[]
  config?: Config
  running?: boolean
  visitorsUnsaved?: boolean
  addresses?: { url: string; qr: string }[]
  networkIssue?: string
  code?: string
  expires?: number
}
export type FileTarget = { name: string; dir?: string; fileID?: string }
export type SavedFile = FileTarget & { duplicate: boolean }
type Native = {
  State(): Promise<State>
  Start(): Promise<void>
  Stop(): Promise<void>
  Activity(): Promise<ActivityState>
  CheckSpace(bytes: number): Promise<Space | null>
  ImportJob(dir: string, path: string, id: string): Promise<SavedFile>
  CancelImport(id: string): Promise<void>
  History(): Promise<TransferHistory>
  ClearHistory(): Promise<void>
  Disconnect(id: string): Promise<void>
  Configure(cfg: Config): Promise<void>
  SetDark(dark: boolean): Promise<void>
  SetAccess(mode: 'read' | 'write' | 'upload'): Promise<void>
  ExtendSharing(deadline: number): Promise<void>
  ClipboardFiles(): Promise<string[] | null>
  SetTemporary(enabled: boolean, minutes: number): Promise<void>
  PickFolder(): Promise<string>
  PickFiles(): Promise<string[]>
  PlanImport(dir: string, paths: string[]): Promise<ImportItem[]>
  Import(dir: string, path: string): Promise<SavedFile>
  Files(dir: string): Promise<Entry[]>
  Send(target: string, text: string, id: string): Promise<void>
  Open(dir: string, name: string): Promise<void>
  FileTarget(dir: string, name: string): Promise<FileTarget>
  FileAction(file: FileTarget, action: 'locate' | 'open' | 'path' | 'rename' | 'delete', next: string): Promise<string>
}
declare global {
  interface Window {
    go?: { main: { Desktop: Native } }
    runtime: {
      Quit(): void
      WindowMinimise(): void
      WindowToggleMaximise(): void
      EventsOn(name: string, callback: (...args: any[]) => void): () => void
      OnFileDrop(callback: (x: number, y: number, paths: string[]) => void, target: boolean): void
      ClipboardSetText(text: string): Promise<boolean>
    }
  }
}
export const desktop = window.go?.main?.Desktop
export const ios = !desktop && (/iPhone|iPad|iPod/.test(navigator.userAgent) ||
  (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1))
export const runtime = window.runtime
export class RequestError extends Error {
  constructor(
    public status: number,
    msg: string,
  ) {
    super(msg)
  }
}
export async function api<T = void>(url: string, body?: unknown): Promise<T> {
  const response = await fetch(
    '/api/' + url,
    body === undefined
      ? {}
      : {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-AirToss': '1' },
          body: JSON.stringify(body),
        },
  )
  if (!response.ok) throw new RequestError(response.status, (await response.text()).trim())
  return response.status === 204 ? (undefined as T) : response.json()
}
export function requestID() {
  // LAN HTTP pages don't have crypto.randomUUID().
  return Array.from(crypto.getRandomValues(new Uint32Array(4)), n => n.toString(16).padStart(8, '0')).join('')
}
// Create the ID at activation, never at render time. The download manager
// reuses this URL for its probe, parallel ranges and retries.
export function downloadURL(href: string) {
  const url = new URL(href, location.href)
  url.searchParams.set('dl', requestID())
  return url.href
}
export function tagDownload(event: MouseEvent) {
  const link = event.currentTarget as HTMLAnchorElement
  link.href = downloadURL(link.href)
}
export const smallFileLimit = 8 * 1024 * 1024
const chunkSize = (ios ? 1 : 4) * 1024 * 1024
export type UploadProgress = (done: number, total: number, checkpoint?: boolean) => void

// Read one bounded chunk at a time. Sending an ArrayBuffer avoids relying on
// the browser's networking process to reopen a sliced photo-library file.
function readPart(file: File, offset: number, signal: AbortSignal): Promise<ArrayBuffer> {
  return new Promise((resolve, reject) => {
    if (signal.aborted) return reject(Error('已取消上传'))
    const reader = new FileReader()
    const stop = () => reader.abort()
    const end = Math.min(file.size, offset + chunkSize)
    const timer = window.setTimeout(stop, 15000)
    const cleanup = () => {
      clearTimeout(timer)
      signal.removeEventListener('abort', stop)
    }
    const failed = () => {
      cleanup()
      reject(signal.aborted ? Error('已取消上传') : new RequestError(0, '无法读取视频或文件，请重新选择后上传'))
    }
    reader.onabort = reader.onerror = failed
    reader.onload = () => {
      const bytes = reader.result
      if (!(bytes instanceof ArrayBuffer) || bytes.byteLength !== end - offset) return failed()
      cleanup()
      resolve(bytes)
    }
    signal.addEventListener('abort', stop, { once: true })
    try { reader.readAsArrayBuffer(file.slice(offset, end)) } catch { failed() }
  })
}

// Safari can report bytes queued by the phone long before they reach the
// PC. Sample only an active stream, with at most one request in flight.
function trackReceived(id: string, accept: (bytes: number) => void) {
  let stopped = false
  let controller: AbortController | undefined
  let timer = window.setTimeout(sample, 650)
  async function sample() {
    controller = new AbortController()
    const { signal } = controller
    const deadline = window.setTimeout(() => controller?.abort(), 3000)
    try {
      const r = await fetch('/api/upload-progress', { headers: { 'X-AirToss-Transfer': id }, signal })
      if (r.ok) {
        const bytes = await r.json()
        if (!signal.aborted && Number.isSafeInteger(bytes)) accept(bytes)
      }
    } catch { /* A missed sample does not fail the transfer. */ }
    clearTimeout(deadline)
    if (!stopped) timer = window.setTimeout(sample, 1000)
  }
  return () => { stopped = true; clearTimeout(timer); controller?.abort() }
}

// A number is the host's confirmed offset. A saved result (including a replay
// after a lost final response) is the only signal that the file was published.
async function sendBody(query: URLSearchParams, file: File, id: string, progress: UploadProgress,
  phase: '' | 'part' | 'stream' | 'probe', offset: number, signal: AbortSignal) {
  const body = phase === 'part' ? await readPart(file, offset, signal) : phase === 'probe' ? null : file
  return new Promise<SavedFile | number>((resolve, reject) => {
    if (signal.aborted) return reject(Error('已取消上传'))
    const xhr = new XMLHttpRequest()
    let idle: number | undefined
    let expired = false
    let received = offset
    let stopTracking: (() => void) | undefined
    const abort = () => xhr.abort()
    const cleanup = () => {
      clearTimeout(idle)
      stopTracking?.()
      signal.removeEventListener('abort', abort)
    }
    // Renew on progress instead of killing a slow but healthy request. The
    // last part may also need a long, server-side duplicate comparison.
    function armIdle() {
      if (!phase || expired || signal.aborted) return
      clearTimeout(idle)
      const final = phase === 'stream' ? received === file.size : phase === 'part' && offset + chunkSize >= file.size
      idle = window.setTimeout(() => {
        expired = true
        xhr.abort()
        reject(new RequestError(0, '分片确认超时，请重试'))
        cleanup()
      }, final ? 90000 : 12000)
    }
    if (phase) query.set('phase', phase)
    xhr.open('POST', (desktop ? '/api/paste?' : '/api/upload?') + query)
    xhr.setRequestHeader('X-AirToss', '1')
    if (desktop || phase) xhr.setRequestHeader('X-AirToss-Size', String(file.size))
    if (phase) xhr.setRequestHeader('X-AirToss-Ack', 'json')
    if (phase === 'part' || phase === 'stream') xhr.setRequestHeader('X-AirToss-Offset', String(offset))
    xhr.setRequestHeader('X-AirToss-Transfer', id)
    if (Number.isSafeInteger(file.lastModified) && file.lastModified > 0) {
      xhr.setRequestHeader('X-AirToss-Modified', String(file.lastModified))
    }
    if (phase === 'stream') {
      stopTracking = trackReceived(id, bytes => {
        if (bytes <= received || bytes > file.size) return
        received = bytes
        progress(received, file.size)
        armIdle()
      })
    }
    xhr.upload.onprogress = e => {
      if (phase === 'stream') {
        // Only a server sample can grant the longer duplicate-check window.
        if (e.loaded < file.size) armIdle()
      } else {
        armIdle()
        if (phase !== 'part' || !ios) progress(offset + e.loaded, file.size)
      }
    }
    xhr.onerror = xhr.ontimeout = () => reject(new RequestError(0, '网络中断，请重试'))
    xhr.onabort = () => reject(expired ? new RequestError(0, '分片确认超时，请重试') : Error('传输已中断'))
    xhr.onloadend = cleanup
    xhr.onload = () => {
      if (xhr.status !== 200 && !(phase && xhr.status === 204)) {
        return reject(new RequestError(xhr.status, xhr.responseText.trim()))
      }
      try {
        const value = xhr.status === 204 ? { offset: Number(xhr.getResponseHeader('X-AirToss-Offset') ?? NaN) }
          : JSON.parse(xhr.responseText)
        if ((phase === 'part' || phase === 'probe') && typeof value === 'object' && value !== null) {
          const next = value.offset
          if (!Number.isSafeInteger(next) || next < 0 || next >= file.size ||
            (phase === 'part' && next <= offset)) throw Error()
          return resolve(next)
        }
        if (typeof value !== 'string' || !value) throw Error()
        resolve({
          name: value, duplicate: xhr.getResponseHeader('X-AirToss-Duplicate') === '1',
          dir: decodeURIComponent(xhr.getResponseHeader('X-AirToss-Dir') || ''),
          fileID: xhr.getResponseHeader('X-AirToss-File') || undefined,
        })
      } catch {
        reject(new RequestError(0, '未收到有效的传输确认，请重试'))
      }
    }
    signal.addEventListener('abort', abort, { once: true })
    armIdle()
    try { xhr.send(body) } catch {
      cleanup()
      reject(new RequestError(0, '无法发送分片，请重试'))
    }
  })
}

export async function upload(dir: string, sub: string, file: File, id: string, progress: UploadProgress,
  status: (text: string) => void, readOnly: () => boolean, signal: AbortSignal): Promise<SavedFile> {
  const query = new URLSearchParams({ dir, sub, name: file.name })
  const resumable = !desktop && file.size > smallFileLimit
  // Send the original File once on iOS. Never reopen a giant slice on retry:
  // use the same transfer ID to continue with bounded, individually confirmed parts.
  let stream = resumable && ios
  let offset = 0, retries = 0, probe = resumable
  while (true) {
    if (signal.aborted) throw Error('已取消上传')
    if (readOnly()) throw new RequestError(403, '当前为只读共享，无法上传')
    try {
      const phase = !resumable ? '' : probe ? 'probe' : stream ? 'stream' : 'part'
      const result = await sendBody(query, file, id, progress, phase, offset, signal)
      if (typeof result !== 'number') return result
      progress(result, file.size, probe || result < offset)
      if (probe) {
        if (result > 0) stream = false
        status(result > 0 ? '续传中' : '')
      } else retries = 0
      offset = result
      probe = false
    } catch (e) {
      if (signal.aborted || !resumable || !(e instanceof RequestError) || (e.status !== 0 && e.status !== 409 && e.status < 500) ||
        retries >= 3 || readOnly()) throw e
      stream = false
      status(`等待续传 ${retries + 1}/3`)
      await new Promise<void>(resolve => {
        const finish = () => { clearTimeout(timer); signal.removeEventListener('abort', finish); resolve() }
        const timer = window.setTimeout(finish, 1000 * 2 ** retries)
        signal.addEventListener('abort', finish, { once: true })
        if (signal.aborted) finish()
      })
      retries++
      probe = true
    }
  }
}
export function size(n: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    i++
    n /= 1024
  }
  return Number(n.toFixed(1)) + ' ' + units[i]
}
export function clock(t: number) {
  return new Date(t).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
}
export function fileTime(t: number) {
  const date = new Date(t),
    now = new Date()
  if (date.toDateString() === now.toDateString()) return clock(t)
  return date.toLocaleDateString('zh-CN')
}
