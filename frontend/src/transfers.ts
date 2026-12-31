import { computed, ref, shallowRef, type ComputedRef } from 'vue'
import { api, desktop, type Space, type FileTarget, type ImportItem, requestID, RequestError, smallFileLimit, upload, type UploadProgress } from './api'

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

export function useTransfers(tell: (msg: unknown, target?: FileTarget) => void, reconnect: () => void, readOnly: ComputedRef<boolean>, markNew: (path: string) => void, draining: ComputedRef<boolean>, uploadOnly: ComputedRef<boolean>) {
  const move = ref({ title: '', done: 0, total: 0, speed: 0 })
  const failed = shallowRef<Job[]>([])
  const notice = ref('')
  const space = ref<Space | null>(null)
  const result = ref<{ saved: number; duplicates: number; errors: number; cancelled: boolean; hidden: boolean }>()
  const confirming = ref(false), cancelling = ref(false)
  const activeIDs = new Set<string>()
  let blocked: Job[] = []
  let blockedRetry = false
  let controller: AbortController | undefined
  let cancelPending: Promise<unknown> | undefined
  function clearSpace() {
    if (!space.value) return
    blocked = []
    blockedRetry = false
    space.value = null
    void (desktop ? desktop.CheckSpace(0) : api('cancel', {})).catch(() => {})
  }
  function cancelTransfer() {
    if (!controller || cancelling.value) return
    confirming.value = false
    cancelling.value = true
    const ids = [...activeIDs]
    controller.abort()
    cancelPending = Promise.allSettled(ids.map(id => desktop ? desktop.CancelImport(id) : api('cancel?' + new URLSearchParams({ id }), {})))
  }
  let transferred = 0
  let local: { source: string; report: UploadProgress } | undefined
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
    if (local && path === local.source) local.report(done, total)
  }
  async function run(job: Job, report: UploadProgress, status: (text: string) => void, id: string, signal: AbortSignal) {
    if ('source' in job) {
      if (job.error) throw Error(job.error)
      local = { source: job.source, report }
      try { return await desktop!.ImportJob(job.dir, job.source, id) } finally { local = undefined }
    }
    if (job.entry && !job.file) job.file = await readEntry(job.entry)
    if (signal.aborted) throw Error('已取消上传')
    if (!job.file) {
      const dir = job.dir, sub = join(job.sub, job.name)
      await api('folder?' + new URLSearchParams({ dir, sub }), {})
      return { name: job.name, duplicate: false }
    }
    return upload(job.dir, job.sub, job.file, job.id, report, status, () => readOnly.value, signal)
  }
  function dismiss() {
    failed.value = []
    notice.value = ''
    result.value = undefined
  }
  async function transfer(dir: string, input?: string[] | File[] | DataTransfer) {
    if (move.value.title || readOnly.value || draining.value) return
    if (input && Array.isArray(input) && !input.length) return
    const retry = !input && (!blocked.length || blockedRetry)
    const previous = retry ? result.value : undefined
    const signal = (controller = new AbortController()).signal
    cancelPending = undefined
    confirming.value = cancelling.value = false
    move.value = { title: '正在整理文件…', done: 0, total: 0, speed: 0 }
    let meter: number | undefined
    try {
      let jobs: Job[] = []
      if (!input && blocked.length) jobs = blocked
      else if (!input) {
        for (const job of failed.value) {
          if ('source' in job && job.error) jobs = jobs.concat(await desktop!.PlanImport(job.dir, [job.source]))
          else jobs.push(job)
        }
      } else if (Array.isArray(input) && typeof input[0] === 'string') jobs = await desktop!.PlanImport(dir, input as string[])
      else if (Array.isArray(input)) jobs = filesToJobs(input as File[], dir)
      else jobs = await dropped(input, dir)
      if (!jobs?.length) return
      if (signal.aborted) return
      // Resolve dropped handles before starting; only metadata is needed for
      // the batch total. An unreadable file must not block its siblings.
      for (const job of jobs) {
        if (signal.aborted) return
        if ('entry' in job && job.entry && !job.file) job.file = await readEntry(job.entry).catch(() => undefined)
      }
      move.value.total = jobs.reduce((sum, job) => sum + jobSize(job), 0)
      const bytes = move.value.total
      const ids = jobs.flatMap(job => 'id' in job && jobSize(job) > smallFileLimit ? [job.id] : [])
      const shortage = desktop ? await desktop.CheckSpace(bytes) : await api<Space | undefined>('space', { bytes, ids })
      if (signal.aborted) {
        if (shortage) { space.value = shortage; clearSpace() }
        return
      }
      space.value = shortage || null
      blocked = shortage ? jobs : []
      blockedRetry = !!shortage && retry
      if (shortage) return
      result.value = undefined
      if (retry) dismiss()
      transferred = 0
      const samples = [{ at: performance.now(), bytes: 0 }]
      meter = window.setInterval(() => {
        const at = performance.now()
        samples.push({ at, bytes: transferred })
        while (samples.length > 2 && samples[1].at < at - 3000) samples.shift()
        move.value.speed = (transferred - samples[0].bytes) * 1000 / Math.max(1, at - samples[0].at)
      }, 400)
      const errors: Job[] = []
      let duplicate: FileTarget | undefined
      let privateBatch = uploadOnly.value
      let complete = 0, duplicates = 0, last = '', firstError = '', stopped = false
      let cursor = 0, active = 0
      async function processJob(index: number) {
        const job = jobs[index]
        const name = 'source' in job ? job.source.split(/[\\/]/).pop() : job.name
        const title = `${index + 1}/${jobs.length}　${name}`
        const status = (text: string) => { move.value.title = text ? `${text} · ${title}` : title }
        active++
        const showBatch = () => { move.value.title = `${complete + errors.length}/${jobs.length} 已处理 · ${active} 项上传中` }
        if (active > 1) showBatch()
        else status('')
        let current = jobSize(job), loaded = 0
        // Each request owns its counter. Restored checkpoints count towards
        // completion but are never attributed to the current network speed.
        const report: UploadProgress = (done, total, checkpoint) => {
          move.value.total += total - current
          current = total
          const bytes = Math.min(total, done)
          if (!checkpoint) transferred += Math.max(0, bytes - loaded)
          move.value.done += bytes - loaded
          loaded = bytes
        }
        try {
          if (readOnly.value) throw new RequestError(403, '当前为只读共享，无法上传')
          if (draining.value) throw new RequestError(423, '共享已到期，未开始的任务已停止')
          const id = 'id' in job ? job.id : requestID()
          activeIDs.add(id)
          const saved = await run(job, report, status, id, signal).finally(() => activeIDs.delete(id))
          privateBatch ||= uploadOnly.value
          last = saved.name
          if (saved.duplicate) {
            duplicates++
            duplicate = saved
          } else if (!desktop && 'dir' in saved && saved.dir) markNew(join(saved.dir, saved.name))
          report(current, current)
          complete++
        } catch (e) {
          move.value.done -= loaded
          move.value.total -= current
          if (signal.aborted) return
          errors.push(job)
          firstError ||= `${name}：${e instanceof Error ? e.message : String(e)}`
          if (readOnly.value || (e instanceof RequestError && [401, 403, 410, 423].includes(e.status))) {
            if (!stopped && e instanceof RequestError && e.status === 401) reconnect()
            stopped = true
          }
        } finally {
          active--
          if (active) showBatch()
        }
      }
      // Run contiguous small browser files in a sliding window. Drain it before
      // a large file, empty folder, or native import (one native progress source).
      function small(job: Job) {
        return !desktop && 'file' in job && !!job.file && job.file.size <= smallFileLimit
      }
      async function worker() {
        while (!signal.aborted && !stopped && cursor < jobs.length && small(jobs[cursor])) await processJob(cursor++)
      }
      while (!signal.aborted && !stopped && cursor < jobs.length) {
        if (small(jobs[cursor])) await Promise.all([worker(), worker(), worker()])
        else await processJob(cursor++)
      }
      if (stopped && !signal.aborted) for (const pending of jobs.slice(cursor)) errors.push(pending)
      if (jobs.length > 1 || signal.aborted || previous || errors.length) {
        result.value = {
          saved: (previous?.saved ?? 0) + complete - duplicates,
          duplicates: (previous?.duplicates ?? 0) + duplicates,
          errors: errors.length, cancelled: signal.aborted, hidden: privateBatch || !!previous?.hidden,
        }
      }
      if (signal.aborted) {
        if (errors.length) {
          failed.value = failed.value.concat(errors)
          notice.value = `${failed.value.length} 项待重试。${firstError}`
        }
        await cancelPending
        return
      }
      const summary = privateBatch ? `已接收 ${complete} 项` : `已完成 ${complete - duplicates} 项` + (duplicates ? `，跳过 ${duplicates} 个重复文件` : '')
      if (errors.length) {
        failed.value = failed.value.concat(errors)
        notice.value = `${summary}，${failed.value.length} 项待重试。${firstError}`
      } else if (duplicates && !privateBatch) tell(complete === 1 ? `已跳过重复文件：${last}` : summary, duplicate)
      else if (!result.value) tell(privateBatch ? '电脑已接收' : complete === 1 ? `传输完成：${last}` : `传输完成，共 ${complete} 项`)
    } catch (e) {
      tell(e)
    } finally {
      window.clearInterval(meter)
      move.value.title = ''
      controller = undefined
      confirming.value = cancelling.value = false
    }
  }
  return { move, eta, progress, notice, dismiss, transfer, space, clearSpace, result, confirming, cancelling, cancelTransfer }
}
