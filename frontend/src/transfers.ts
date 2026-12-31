import { computed, ref, shallowRef, type ComputedRef } from 'vue'
import { api, desktop, type FileTarget, type ImportItem, requestID, RequestError, upload } from './api'

type WebJob = {
  dir: string
  sub: string
  name: string
  file?: File
  entry?: FileSystemFileEntry
  id: string
}
type Job = ImportItem | WebJob

function join(dir: string, name: string) {
  return dir ? `${dir}/${name}` : name
}

async function walk(entry: FileSystemEntry, dir: string, sub: string, jobs: WebJob[]) {
  if (entry.name.startsWith('.')) return
  if (entry.isFile) {
    jobs.push({ dir, sub, name: entry.name, entry: entry as FileSystemFileEntry, id: requestID() })
    return
  }
  const start = jobs.length
  const reader = (entry as FileSystemDirectoryEntry).createReader()
  // Chromium may return only 100 children at a time.
  for (;;) {
    const entries = await new Promise<FileSystemEntry[]>((ok, fail) => reader.readEntries(ok, fail))
    if (!entries.length) break
    for (const child of entries) await walk(child, dir, join(sub, entry.name), jobs)
  }
  if (jobs.length === start) jobs.push({ dir, sub, name: entry.name, id: requestID() })
}

async function dropped(data: DataTransfer, dir: string) {
  // Read all handles before the synchronous drop event ends.
  const entries = Array.from(data.items, item => item.webkitGetAsEntry?.()).filter(e => !!e)
  if (!entries.length) return filesToJobs(Array.from(data.files), dir)
  const jobs: WebJob[] = []
  for (const entry of entries) await walk(entry, dir, '', jobs)
  return jobs
}

function filesToJobs(files: File[], dir: string): WebJob[] {
  return files.map(file => ({ dir, name: file.name, sub: '', file, id: requestID() }))
}

export function clipboardImages(files: FileList) {
  const extensions: Record<string, string> = {
    'image/png': 'png', 'image/jpeg': 'jpg', 'image/gif': 'gif', 'image/webp': 'webp', 'image/bmp': 'bmp',
  }
  const now = new Date()
  const stamp = new Date(now.getTime() - now.getTimezoneOffset() * 60000)
    .toISOString().slice(0, 19).replace('T', ' ').replaceAll(':', '-')
  return Array.from(files).filter(f => extensions[f.type]).map(f =>
    new File([f], `截图 ${stamp}.${extensions[f.type]}`, { type: f.type }),
  )
}

function jobSize(job: Job) {
  return 'source' in job ? job.size : job.file?.size ?? 0
}

function readEntry(entry: FileSystemFileEntry) {
  return new Promise<File>((ok, fail) => entry.file(ok, fail))
}

export function useTransfers(tell: (msg: unknown, target?: FileTarget) => void, reconnect: () => void, readOnly: ComputedRef<boolean>, markNew: (path: string) => void) {
  const move = ref({ title: '', done: 0, total: 0, speed: 0 })
  const failed = shallowRef<Job[]>([])
  const notice = ref('')
  let base = 0, current = 0, loaded = 0, transferred = 0
  let source: string | undefined
  const eta = computed(() => {
    const { done, total, speed } = move.value
    if (!total || done >= total) return '正在确认…'
    if (!speed) return '估算中…'
    const seconds = Math.ceil((total - done) / speed)
    if (seconds < 60) return `约 ${seconds} 秒`
    if (seconds < 3600) return `约 ${Math.ceil(seconds / 60)} 分钟`
    return `约 ${(seconds / 3600).toFixed(1)} 小时`
  })
  function progress(done: number, total: number, path?: string) {
    if (!move.value.title || path !== source) return
    // A local file may have changed size since the directory was enumerated.
    move.value.total += total - current
    current = total
    const bytes = Math.min(total, done)
    transferred += Math.max(0, bytes - loaded)
    loaded = bytes
    move.value.done = base + bytes
  }
  async function run(job: Job) {
    if ('source' in job) {
      if (job.error) throw Error(job.error)
      return desktop!.Import(job.dir, job.source)
    }
    if (job.entry && !job.file) job.file = await readEntry(job.entry)
    if (!job.file) {
      const dir = job.dir, sub = join(job.sub, job.name)
      await api('folder?' + new URLSearchParams({ dir, sub }), {})
      return { name: job.name, duplicate: false }
    }
    return upload(job.dir, job.sub, job.file, job.id, progress)
  }
  function dismiss() {
    failed.value = []
    notice.value = ''
  }
  async function transfer(dir: string, input?: string[] | File[] | DataTransfer) {
    if (move.value.title || readOnly.value) return
    move.value = { title: '正在整理文件…', done: 0, total: 0, speed: 0 }
    let meter: number | undefined
    try {
      let jobs: Job[] = []
      if (!input) {
        for (const job of failed.value) {
          if ('source' in job && job.error) jobs = jobs.concat(await desktop!.PlanImport(job.dir, [job.source]))
          else jobs.push(job)
        }
        dismiss()
      } else if (Array.isArray(input) && typeof input[0] === 'string') jobs = await desktop!.PlanImport(dir, input as string[])
      else if (Array.isArray(input)) jobs = filesToJobs(input as File[], dir)
      else jobs = await dropped(input, dir)
      if (!jobs?.length) return
      // Resolve dropped handles before starting; only metadata is needed for
      // the batch total. An unreadable file must not block its siblings.
      for (const job of jobs) {
        if ('entry' in job && job.entry) job.file = await readEntry(job.entry).catch(() => undefined)
      }
      move.value.total = jobs.reduce((sum, job) => sum + jobSize(job), 0)
      base = transferred = 0
      const samples = [{ at: performance.now(), bytes: 0 }]
      meter = window.setInterval(() => {
        const at = performance.now()
        samples.push({ at, bytes: transferred })
        while (samples.length > 2 && samples[1].at < at - 3000) samples.shift()
        move.value.speed = (transferred - samples[0].bytes) * 1000 / Math.max(1, at - samples[0].at)
      }, 400)
      const errors: Job[] = []
      let duplicate: FileTarget | undefined
      let complete = 0, duplicates = 0, last = '', firstError = ''
      for (const [i, job] of jobs.entries()) {
        const name = 'source' in job ? job.source.split(/[\\/]/).pop() : job.name
        move.value.title = `${i + 1}/${jobs.length}　${name}`
        source = 'source' in job ? job.source : undefined
        current = jobSize(job)
        loaded = 0
        try {
          if (readOnly.value) throw new RequestError(403, '当前为只读共享，无法上传')
          const saved = await run(job)
          last = saved.name
          if (saved.duplicate) {
            duplicates++
            duplicate = saved
          } else if (!desktop && 'dir' in saved && saved.dir) markNew(join(saved.dir, saved.name))
          progress(current, current, source)
          base += current
          complete++
        } catch (e) {
          move.value.done = base
          move.value.total -= current
          errors.push(job)
          firstError ||= `${name}：${e instanceof Error ? e.message : String(e)}`
          if (readOnly.value || (e instanceof RequestError && [401, 403].includes(e.status))) {
            for (const pending of jobs.slice(i + 1)) errors.push(pending)
            if (e instanceof RequestError && e.status === 401) reconnect()
            break
          }
        }
      }
      const summary = `已完成 ${complete - duplicates} 项` + (duplicates ? `，跳过 ${duplicates} 个重复文件` : '')
      if (errors.length) {
        failed.value = failed.value.concat(errors)
        notice.value = `${summary}，${failed.value.length} 项待重试。${firstError}`
      } else if (duplicates) tell(complete === 1 ? `已跳过重复文件：${last}` : summary, duplicate)
      else tell(complete === 1 ? `传输完成：${last}` : `传输完成，共 ${complete} 项`)
    } catch (e) {
      tell(e)
    } finally {
      window.clearInterval(meter)
      source = undefined
      move.value.title = ''
    }
  }
  return { move, eta, progress, notice, dismiss, transfer }
}
