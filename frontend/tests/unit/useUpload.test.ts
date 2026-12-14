import { describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterUploadAction, buildTusOptions, idempotencyKey, restartDecision, resolveImportId, uploadRejection, useUpload } from '../../app/composables/useUpload'

/**
 * The pure tus helpers of the upload composable (Task 8): options shape,
 * idempotency key, import-id resolution and the client-side file gate.
 * The composable itself (`useUpload()`) runs against a mocked tus class —
 * the review's fix-round tests drive `start`'s single-upload guard, and
 * the finished-upload decision through a real vue-router.
 */

// Every tus Upload the composable constructs, in order.
const instances = vi.hoisted(() => [] as Array<{ start: ReturnType<typeof vi.fn>; abort: ReturnType<typeof vi.fn> }>)
vi.mock('tus-js-client', () => ({
  Upload: class {
    file: File
    options: Record<string, unknown>
    url = 'http://api/uploads/U1'
    start = vi.fn()
    abort = vi.fn(() => Promise.resolve())
    findPreviousUploads = vi.fn(() => Promise.resolve([]))
    resumeFromPreviousUpload = vi.fn()
    constructor(file: File, options: Record<string, unknown>) {
      this.file = file
      this.options = options
      instances.push(this as unknown as { start: ReturnType<typeof vi.fn>; abort: ReturnType<typeof vi.fn> })
    }
  },
}))

/** Lets the composable's findPreviousUploads → start microtasks settle. */
function settle(): Promise<void> {
  return flushPromises()
}

describe('useUpload helpers', () => {
  it('tus options carry filename, idempotency key, tracing headers', () => {
    const f = new File(['x'], 'best.xlsx', { lastModified: 1 })
    const o = buildTusOptions(f, 'http://api', { 'X-PostHog-Distinct-Id': 'd' })
    expect(o.endpoint).toBe('http://api/uploads/'); expect(o.metadata).toEqual({ filename: 'best.xlsx' })
    expect(o.headers).toEqual({ 'Idempotency-Key': 'gyver-best.xlsx-1-1', 'X-PostHog-Distinct-Id': 'd' })
  })

  it('tus options carry chunk size, retry delays and resumability', () => {
    const o = buildTusOptions(new File(['x'], 'best.xlsx', { lastModified: 1 }), 'http://api', {})
    expect(o.chunkSize).toBe(8 * 1024 * 1024)
    expect(o.retryDelays).toEqual([0, 1000, 3000, 5000])
    expect(o.storeFingerprintForResuming).toBe(true)
  })

  it('the endpoint tolerates a trailing slash on the API base URL', () => {
    const o = buildTusOptions(new File(['x'], 'best.xlsx', { lastModified: 1 }), 'http://api/', {})
    expect(o.endpoint).toBe('http://api/uploads/')
  })

  it('idempotency key format', () => {
    expect(idempotencyKey(new File(['ab'], 'worst.xlsm', { lastModified: 1700000000000 })))
      .toBe('gyver-worst.xlsm-2-1700000000000')
    expect(idempotencyKey(new File([], 'typical.csv', { lastModified: 7 })))
      .toBe('gyver-typical.csv-0-7')
  })

  it('resolveImportId prefers header', async () => { expect(await resolveImportId('I1', 'http://api/uploads/U1', async () => 'I2')).toBe('I1') })

  it('resolveImportId falls back to upload_id', async () => {
    const seen: string[] = []
    expect(await resolveImportId(null, 'http://api/uploads/U1', async u => { seen.push(u); return 'I2' })).toBe('I2'); expect(seen).toEqual(['U1'])
  })

  it('resolveImportId reads the last path segment of the upload URL', async () => {
    const seen: string[] = []
    await resolveImportId(null, 'http://api/uploads/9f2c/', async u => { seen.push(u); return null })
    expect(seen).toEqual(['9f2c'])
  })

  it('resolveImportId returns null when neither header nor lookup yields an id', async () => {
    expect(await resolveImportId(null, 'http://api/uploads/U1', async () => null)).toBeNull()
    expect(await resolveImportId('', 'http://api/uploads/U1', async () => null)).toBeNull()
  })

  it('rejects legacy .xls client-side with the backend hint', () => {
    expect(uploadRejection(new File(['x'], 'old.xls'))).toContain('Save the file as .xlsx')
  })

  it('rejects files with other extensions without starting an upload', () => {
    expect(uploadRejection(new File(['x'], 'report.pdf'))).toContain('.xlsx')
    expect(uploadRejection(new File(['x'], 'noext'))).not.toBeNull()
    expect(uploadRejection(new File(['x'], 'archive.tar.gz'))).not.toBeNull()
  })

  it('accepts the three supported extensions, case-insensitively', () => {
    expect(uploadRejection(new File(['x'], 'best.xlsx'))).toBeNull()
    expect(uploadRejection(new File(['x'], 'BEST.XLSX'))).toBeNull()
    expect(uploadRejection(new File(['x'], 'typical.xlsm'))).toBeNull()
    expect(uploadRejection(new File(['x'], 'rows.CSV'))).toBeNull()
  })

  it('a finished upload navigates only from the exact /imports path, otherwise toasts', () => {
    expect(afterUploadAction('/imports', 'I1')).toEqual({ kind: 'navigate', to: '/imports/I1' })
    expect(afterUploadAction('/clients', 'I1')).toEqual({ kind: 'toast' })
    expect(afterUploadAction('/invoices?status=blocked', 'I1')).toEqual({ kind: 'toast' })
    // Another import's review page is not "on /imports": toast, never steal the view.
    expect(afterUploadAction('/imports/other', 'I1')).toEqual({ kind: 'toast' })
  })

  it('the decision reads the live router current route, not a frozen captured route', async () => {
    // The composable captures the router at setup and reads
    // router.currentRoute.value.path when an upload finishes; this is that
    // exact expression against a real router whose route keeps moving.
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/imports', name: 'imports', component: {} },
        { path: '/imports/other', name: 'import', component: {} },
        { path: '/clients', name: 'clients', component: {} },
      ],
    })
    await router.push('/clients')
    expect(afterUploadAction(router.currentRoute.value.path, 'I1')).toEqual({ kind: 'toast' })
    await router.push('/imports')
    expect(afterUploadAction(router.currentRoute.value.path, 'I1')).toEqual({ kind: 'navigate', to: '/imports/I1' })
    await router.push('/imports/other')
    expect(afterUploadAction(router.currentRoute.value.path, 'I1')).toEqual({ kind: 'toast' })
  })

  it('restartDecision: an active transfer is never duplicated, a paused one resumes', () => {
    expect(restartDecision(undefined)).toBe('new')
    expect(restartDecision('done')).toBe('new')
    expect(restartDecision('error')).toBe('new')
    expect(restartDecision('uploading')).toBe('ignore')
    expect(restartDecision('paused')).toBe('resume')
  })
})

describe('useUpload start guard', () => {
  it('starting the same file twice while uploading never constructs a second tus upload', async () => {
    const before = instances.length
    const { start } = useUpload()
    const f = new File(['ab'], 'same.xlsx', { lastModified: 42 })
    start(f)
    await settle()
    start(f) // still uploading: ignored, the first transfer keeps running
    await settle()
    expect(instances.length).toBe(before + 1)
  })

  it('starting a paused file resumes the existing upload instead of a new one', async () => {
    const before = instances.length
    const { start, pause } = useUpload()
    const f = new File(['abc'], 'paused.xlsx', { lastModified: 43 })
    const key = idempotencyKey(f)
    start(f)
    await settle()
    pause(key)
    start(f) // paused: resumes it
    await settle()
    expect(instances.length).toBe(before + 1)
    expect(instances.at(-1)?.abort).toHaveBeenCalledTimes(1) // the pause
    expect(instances.at(-1)?.start).toHaveBeenCalledTimes(2) // created once, then resumed
  })

  it('pause stops the transfer and resume starts the same upload again', async () => {
    const before = instances.length
    const { start, pause, resume, uploads } = useUpload()
    const f = new File(['abc'], 'resumed.xlsx', { lastModified: 45 })
    const key = idempotencyKey(f)
    start(f)
    await settle()
    expect(instances.length).toBe(before + 1)
    expect(instances.at(-1)?.start).toHaveBeenCalledTimes(1)

    pause(key)
    expect(uploads.value.find(u => u.key === key)?.state).toBe('paused')
    expect(instances.at(-1)?.abort).toHaveBeenCalledTimes(1)

    resume(key)
    expect(uploads.value.find(u => u.key === key)?.state).toBe('uploading')
    expect(instances.at(-1)?.start).toHaveBeenCalledTimes(2)
    expect(instances.length).toBe(before + 1)
  })

  it('starting a file whose row errored creates a fresh upload and aborts the leftover', async () => {
    const before = instances.length
    const { start, uploads } = useUpload()
    const f = new File(['abcd'], 'errored.xlsx', { lastModified: 44 })
    const key = idempotencyKey(f)
    start(f)
    await settle()
    const entry = uploads.value.find(u => u.key === key)
    expect(entry?.state).toBe('uploading')
    entry!.state = 'error'
    start(f) // errored: a new transfer, the dead instance aborted first
    await settle()
    expect(instances.length).toBe(before + 2)
    expect(instances.at(-2)?.abort).toHaveBeenCalled()
    expect(uploads.value.filter(u => u.key === key)).toHaveLength(1)
    expect(uploads.value.find(u => u.key === key)?.state).toBe('uploading')
  })
})
