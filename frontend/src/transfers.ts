import { ref, shallowRef } from 'vue'
import { api, desktop, type ImportItem, requestID, RequestError, upload } from './api'

type WebJob = {
  dir: string
  sub: string
  name: string
  file?: File | FileSystemFileEntry
  id: string
}
type Job = ImportItem | WebJob

function join(dir: string, name: string) {
  return dir ? `${dir}/${name}` : name
}

async function walk(entry: FileSystemEntry, dir: string, sub: string, jobs: WebJob[]) {
  if (entry.name.startsWith('.')) return
  if (entry.isFile) {
    jobs.push({ dir, sub, name: entry.name, file: entry as FileSystemFileEntry, id: requestID() })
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

export function useTransfers(tell: (msg: unknown) => void, reconnect: () => void) {
  const move = ref({ title: '', done: 0, total: 0, speed: 0 })
  const failed = shallowRef<Job[]>([])
  const notice = ref('')
  let started = 0
  function progress(done: number, total: number) {
    Object.assign(move.value, { done, total, speed: done / Math.max(0.1, (Date.now() - started) / 1000) })
  }
  async function run(job: Job) {
    if ('source' in job) {
      if (job.error) throw Error(job.error)
      return desktop!.Import(job.dir, job.source)
    }
    if (!job.file) {
      const dir = join(job.dir, join(job.sub, job.name))
      await api('folder?' + new URLSearchParams({ dir }), {})
      return job.name
    }
    const source = job.file
    const file = source instanceof File ? source : await new Promise<File>((ok, fail) => source.file(ok, fail))
    return upload(job.dir, job.sub, file, job.id, progress)
  }
  function dismiss() {
    failed.value = []
    notice.value = ''
  }
  async function transfer(dir: string, input?: string[] | File[] | DataTransfer) {
    if (move.value.title) return
    move.value.title = '正在整理文件…'
    try {
      let jobs: Job[] = []
      if (!input) {
        for (const job of failed.value) {
          if ('source' in job && job.error) jobs = jobs.concat(await desktop!.PlanImport(job.dir, [job.source]))
          else jobs.push(job)
        }
        dismiss()
      } else if (desktop) jobs = await desktop.PlanImport(dir, input as string[])
      else if (Array.isArray(input)) jobs = filesToJobs(input as File[], dir)
      else jobs = await dropped(input, dir)
      if (!jobs?.length) return
      const errors: Job[] = []
      let complete = 0, last = '', firstError = ''
      for (const [i, job] of jobs.entries()) {
        const name = 'source' in job ? job.source.split(/[\\/]/).pop() : job.name
        move.value = { title: `${i + 1}/${jobs.length}　${name}`, done: 0, total: 0, speed: 0 }
        started = Date.now()
        try {
          last = await run(job)
          complete++
        } catch (e) {
          errors.push(job)
          firstError ||= `${name}：${e instanceof Error ? e.message : String(e)}`
          if (e instanceof RequestError && e.status === 401) {
            for (const pending of jobs.slice(i + 1)) errors.push(pending)
            reconnect()
            break
          }
        }
      }
      if (errors.length) {
        failed.value = failed.value.concat(errors)
        notice.value = `已完成 ${complete} 项，${failed.value.length} 项待重试。${firstError}`
      } else tell(complete === 1 ? `传输完成：${last}` : `传输完成，共 ${complete} 项`)
    } catch (e) {
      tell(e)
    } finally {
      move.value.title = ''
    }
  }
  return { move, progress, notice, dismiss, transfer }
}
