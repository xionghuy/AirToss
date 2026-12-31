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
export type State = {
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
export function upload(dir: string, sub: string, file: File, id: string, progress: (bytes: number, total: number) => void) {
  return new Promise<SavedFile>((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', (desktop ? '/api/paste?' : '/api/upload?') + new URLSearchParams({ dir, sub, name: file.name }))
    xhr.setRequestHeader('X-AirToss', '1')
    if (desktop) xhr.setRequestHeader('X-AirToss-Size', String(file.size))
    xhr.setRequestHeader('X-AirToss-Transfer', id)
    if (Number.isSafeInteger(file.lastModified) && file.lastModified > 0) {
      xhr.setRequestHeader('X-AirToss-Modified', String(file.lastModified))
    }
    xhr.upload.onprogress = (e) => progress(e.loaded, file.size)
    xhr.onerror = () => reject(new Error('网络中断，请重试'))
    xhr.onabort = () => reject(new Error('传输已中断'))
    xhr.onload = () => {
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
    xhr.send(file)
  })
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
