export type Config = {
  folder: string
  pinMode: 'none' | 'random' | 'fixed'
}
export type Entry = { name: string; dir: boolean; size: number; time: number; image: boolean }
type Device = { id: string; name: string }
export type State = {
  me: string
  dark: boolean
  host: string
  devices: Device[]
  messages: { from: string; to: string; name: string; text: string; time: number }[]
  config?: Config
  url?: string
  code?: string
  qr?: string
}
type Native = {
  State(): Promise<State>
  Start(): Promise<void>
  Stop(): Promise<void>
  Configure(cfg: Config): Promise<void>
  SetDark(dark: boolean): Promise<void>
  PickFolder(): Promise<string>
  PickFiles(): Promise<string[]>
  Import(dir: string, path: string): Promise<string>
  Files(dir: string): Promise<Entry[]>
  Send(target: string, text: string): Promise<void>
  Open(dir: string, name: string): Promise<void>
}
declare global {
  interface Window {
    go?: { main: { Desktop: Native } }
    runtime: {
      Quit(): void
      WindowMinimise(): void
      WindowToggleMaximise(): void
      EventsOn(name: string, callback: (...args: any[]) => void): void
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
export function upload(dir: string, file: File, progress: (bytes: number, total: number) => void) {
  return new Promise<string>((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', '/api/upload?' + new URLSearchParams({ dir, name: file.name }))
    xhr.setRequestHeader('X-AirToss', '1')
    if (Number.isSafeInteger(file.lastModified) && file.lastModified > 0) {
      xhr.setRequestHeader('X-AirToss-Modified', String(file.lastModified))
    }
    xhr.upload.onprogress = (e) => progress(e.loaded, file.size)
    xhr.onerror = () => reject(new Error('网络中断，请重试'))
    xhr.onload = () => {
      if (xhr.status === 200) resolve(JSON.parse(xhr.responseText))
      else reject(new RequestError(xhr.status, xhr.responseText.trim()))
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
