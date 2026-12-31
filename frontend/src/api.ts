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
export const smallFileLimit = 8 * 1024 * 1024
const chunkSize = 4 * 1024 * 1024
export type UploadProgress = (done: number, total: number, checkpoint?: boolean) => void

// A number is the host's confirmed offset. A saved result (including a replay
// after a lost final response) is the only signal that the file was published.
function sendBody(query: URLSearchParams, file: File, id: string, progress: UploadProgress,
  phase: '' | 'part' | 'probe', offset: number, signal: AbortSignal) {
  return new Promise<SavedFile | number>((resolve, reject) => {
    if (signal.aborted) return reject(Error('已取消上传'))
    const xhr = new XMLHttpRequest()
    const abort = () => xhr.abort()
    signal.addEventListener('abort', abort, { once: true })
    xhr.onloadend = () => signal.removeEventListener('abort', abort)
    if (phase) query.set('phase', phase)
    xhr.open('POST', (desktop ? '/api/paste?' : '/api/upload?') + query)
    xhr.setRequestHeader('X-AirToss', '1')
    if (desktop || phase) xhr.setRequestHeader('X-AirToss-Size', String(file.size))
    if (phase === 'part') xhr.setRequestHeader('X-AirToss-Offset', String(offset))
    xhr.setRequestHeader('X-AirToss-Transfer', id)
    if (Number.isSafeInteger(file.lastModified) && file.lastModified > 0) {
      xhr.setRequestHeader('X-AirToss-Modified', String(file.lastModified))
    }
    if (phase) xhr.timeout = 90000
    xhr.upload.onprogress = e => progress(offset + e.loaded, file.size)
    xhr.onerror = xhr.ontimeout = () => reject(new RequestError(0, '网络中断，请重试'))
    xhr.onabort = () => reject(new Error('传输已中断'))
    xhr.onload = () => {
      if (phase && xhr.status === 204) {
        const value = xhr.getResponseHeader('X-AirToss-Offset')
        const next = Number(value)
        if (!value || !Number.isSafeInteger(next) || next < 0 || next >= file.size ||
          (phase === 'part' && next === offset)) return reject(Error('未收到有效的续传进度'))
        return resolve(next)
      }
      if (xhr.status !== 200) return reject(new RequestError(xhr.status, xhr.responseText.trim()))
      try {
        resolve({
          name: JSON.parse(xhr.responseText), duplicate: xhr.getResponseHeader('X-AirToss-Duplicate') === '1',
          dir: decodeURIComponent(xhr.getResponseHeader('X-AirToss-Dir') || ''),
          fileID: xhr.getResponseHeader('X-AirToss-File') || undefined,
        })
      } catch {
        reject(new Error('未收到传输确认，请重试'))
      }
    }
    xhr.send(phase === 'probe' ? null : phase === 'part' ? file.slice(offset, offset + chunkSize) : file)
  })
}

export async function upload(dir: string, sub: string, file: File, id: string, progress: UploadProgress,
  status: (text: string) => void, readOnly: () => boolean, signal: AbortSignal): Promise<SavedFile> {
  const query = new URLSearchParams({ dir, sub, name: file.name })
  const resumable = !desktop && file.size > smallFileLimit
  let offset = 0, retries = 0, probe = resumable
  while (true) {
    if (readOnly()) throw new RequestError(403, '当前为只读共享，无法上传')
    try {
      const result = await sendBody(query, file, id, progress, !resumable ? '' : probe ? 'probe' : 'part', offset, signal)
      if (typeof result !== 'number') return result
      progress(result, file.size, probe || result < offset)
      if (probe) status(result > 0 ? '续传中' : '')
      else retries = 0
      offset = result
      probe = false
    } catch (e) {
      if (!resumable || !(e instanceof RequestError) || (e.status !== 0 && e.status !== 409 && e.status < 500) ||
        retries >= 3 || readOnly()) throw e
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
