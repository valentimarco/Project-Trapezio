import { useQueryCache, type EntryKey } from '@pinia/colada'
import { reactive, ref, type Ref } from 'vue'
import { Upload, type DetailedError, type HttpRequest, type HttpResponse } from 'tus-js-client'
import { tracingHeaders } from '~/plugins/posthog.client'
import { qk } from '~/utils/queryKeys'
import { toUiError } from '~/utils/apiError'

/**
 * The resumable upload (Task 8): one tus 1.0.0 upload per workbook, the
 * state kept at module level so an upload survives navigating away from
 * `/imports` (the user can browse the app while a big file transfers).
 *
 * Pure helpers (`idempotencyKey`, `buildTusOptions`, `resolveImportId`,
 * `uploadRejection`) are exported for the unit tests; the composable
 * itself needs a query cache, a router and a toaster, and is verified by
 * the browser check instead.
 */

/** tus-js-client does not export its `UploadOptions`; these are the fields we set. */
export interface TusUploadOptions {
  endpoint: string
  metadata: { filename: string }
  headers: Record<string, string>
  chunkSize: number
  retryDelays: number[]
  storeFingerprintForResuming: boolean
}

/**
 * `gyver-<name>-<size>-<lastModified>`: the `Idempotency-Key` that makes
 * the backend return the same live import when a create is retried.
 */
export function idempotencyKey(file: File): string {
  return `gyver-${file.name}-${file.size}-${file.lastModified}`
}

/** The tus options for one file (the callbacks are added by `useUpload`). */
export function buildTusOptions(file: File, apiUrl: string, headers: Record<string, string>): TusUploadOptions {
  return {
    endpoint: `${apiUrl.replace(/\/+$/, '')}/uploads/`,
    metadata: { filename: file.name },
    headers: { 'Idempotency-Key': idempotencyKey(file), ...headers },
    chunkSize: 8 * 1024 * 1024,
    retryDelays: [0, 1000, 3000, 5000],
    storeFingerprintForResuming: true,
  }
}

/** The upload id is the last path segment of the upload URL tus reports. */
function uploadIdOf(uploadUrl: string): string {
  return uploadUrl.split('/').filter(Boolean).at(-1) ?? ''
}

/**
 * The import a finished upload created: the `Gyver-Import-Id` header of the
 * completing `PATCH` when the backend sent it, otherwise one lookup by
 * upload id. Null when neither yields anything.
 */
export async function resolveImportId(
  headerId: string | null,
  uploadUrl: string,
  findByUpload: (uploadId: string) => Promise<string | null>,
): Promise<string | null> {
  if (headerId) return headerId
  return (await findByUpload(uploadIdOf(uploadUrl))) ?? null
}

/** The extensions the backend accepts (openapi: uploads). */
const ACCEPTED_EXTS = ['xlsx', 'xlsm', 'csv']

/**
 * The client-side gate before any byte is sent — the backend refuses these
 * too, with the same hint for legacy `.xls`. Returns the message to show,
 * or null when the file can be uploaded.
 */
export function uploadRejection(file: File): string | null {
  const dot = file.name.lastIndexOf('.')
  const ext = dot === -1 ? '' : file.name.slice(dot + 1).toLowerCase()
  if (ext === 'xls') return 'Legacy .xls workbooks are not supported. Save the file as .xlsx and upload that.'
  if (!ACCEPTED_EXTS.includes(ext)) {
    return `"${file.name}" cannot be imported — only .xlsx, .xlsm and .csv workbooks are supported.`
  }
  return null
}

/** One upload as the dropzone shows it. */
export interface UploadState {
  key: string
  fileName: string
  bytesSent: number
  bytesTotal: number
  state: 'uploading' | 'paused' | 'done' | 'error'
  /** The import the finished upload created (when the id could be resolved). */
  importId?: string
  /** Set when the backend answered with a duplicate: the import to open instead. */
  duplicateOf?: string
  /** The message an errored upload shows. */
  error?: string
}

/** What a finished upload does with the user. */
export type UploadArrival =
  | { kind: 'navigate'; to: string }
  | { kind: 'toast' }

/**
 * Where a finished upload takes the user: straight to the new import when
 * they are still on the list, a toast with an "Open" action when they are
 * anywhere else. The path must match `/imports` exactly — another
 * import's review page is not "on /imports", and navigating away from it
 * would steal the view the user is reading. The composable reads the
 * path from `router.currentRoute.value` (the live route) at finish time:
 * a route captured at setup would freeze at the page the dropzone
 * mounted on.
 */
export function afterUploadAction(currentPath: string, importId: string): UploadArrival {
  return currentPath === '/imports'
    ? { kind: 'navigate', to: `/imports/${importId}` }
    : { kind: 'toast' }
}

/**
 * What starting a file does with the row already showing it: an active
 * transfer is never duplicated — the new upload would resume the same
 * tus URL and the two transfers would fight over the same offset — a
 * paused one just resumes, anything else (no row, done, errored) starts
 * fresh.
 */
export function restartDecision(state: UploadState['state'] | undefined): 'new' | 'ignore' | 'resume' {
  if (state === 'uploading') return 'ignore'
  if (state === 'paused') return 'resume'
  return 'new'
}

// Module level, so uploads survive navigating between pages. The live tus
// objects sit outside Vue: the reactive rows carry everything the UI shows.
const uploads = ref<UploadState[]>([])
const liveUploads = new Map<string, Upload>()

/**
 * `const { uploads, start, pause, resume, cancel } = useUpload()`. Every
 * call shares the same module-level rows; `start` refuses an unsupported
 * file client-side (no tus request at all), never starts a second
 * transfer while one for the same file is active (a paused one resumes),
 * and on success resolves the new import, refreshes the list, and either
 * navigates to it (the user is still on `/imports`, read from the live
 * router) or toasts an "Open" action.
 */
export function useUpload(): {
  uploads: Ref<UploadState[]>
  start: (file: File) => void
  pause: (key: string) => void
  resume: (key: string) => void
  cancel: (key: string) => void
} {
  const config = useRuntimeConfig()
  const { api, unwrap } = useApi()
  const queryCache = useQueryCache()
  const toast = useToast()
  // The app-global router, captured at setup: its `currentRoute` always
  // reads the route that is live when an upload finishes — long after
  // this component may have unmounted. (A `useRoute()` object would be
  // the one injected for the page the dropzone mounted on, frozen once
  // that page is replaced.)
  const router = useRouter()

  /** `GET /imports?upload_id=`: the import of one upload, when the header was missing. */
  async function findByUpload(uploadId: string): Promise<string | null> {
    try {
      const list = await unwrap(api.GET('/imports', { params: { query: { upload_id: uploadId } } }))
      return list.items[0]?.id ?? null
    } catch {
      return null
    }
  }

  /** Everything that happens after the last byte was accepted. */
  async function finish(entry: UploadState, headerId: string | null, upload: Upload): Promise<void> {
    const id = await resolveImportId(headerId, upload.url ?? '', findByUpload)
    entry.state = 'done'
    queryCache.invalidateQueries({ key: qk.imports.all as EntryKey })
    if (!id) return // nothing to open: the refreshed list is where to find it

    // One read to catch a duplicate: the backend cancels it at once with
    // `duplicate_of` set — the upload zone shows the warning instead of
    // navigating (the list row is just a normal cancelled row).
    let duplicateOf: string | null = null
    try {
      const job = await unwrap(api.GET('/imports/{id}', { params: { path: { id } } }))
      duplicateOf = job.duplicate_of
    } catch {
      // Not readable right now: fall through to the normal navigation.
    }
    entry.importId = id
    if (duplicateOf) {
      entry.duplicateOf = duplicateOf
      return
    }
    const arrival = afterUploadAction(router.currentRoute.value.path, id)
    if (arrival.kind === 'navigate') {
      navigateTo(arrival.to)
    } else {
      toast.add({
        title: `“${entry.fileName}” was imported`,
        color: 'success',
        actions: [{ label: 'Open', to: `/imports/${id}` }],
      })
    }
  }

  /** tus's error text (plain bodies like `ERR_UNSUPPORTED_EXT`) as a UI message. */
  function fail(entry: UploadState, error: Error | DetailedError): void {
    const response = (error as DetailedError).originalResponse
    const status = response ? response.getStatus() : 0
    entry.state = 'error'
    entry.error = toUiError(status, response ? response.getBody() : undefined).message
  }

  function entryOf(key: string): UploadState | undefined {
    return uploads.value.find(u => u.key === key)
  }

  function start(file: File): void {
    const rejection = uploadRejection(file)
    if (rejection) {
      // Same shape as a failed upload, so the zone shows it identically;
      // no tus request was made.
      uploads.value.push(reactive({
        key: `${idempotencyKey(file)}-${uploads.value.length}`,
        fileName: file.name,
        bytesSent: 0,
        bytesTotal: file.size,
        state: 'error',
        error: rejection,
      }))
      return
    }

    const key = idempotencyKey(file)
    // One tus transfer per file: an active upload keeps running (a second
    // one would resume the same upload URL and conflict with it), a
    // paused one just resumes. Only a missing, done or errored row
    // starts fresh.
    const restart = restartDecision(entryOf(key)?.state)
    if (restart === 'ignore') return
    if (restart === 'resume') {
      resume(key)
      return
    }

    const entry = reactive<UploadState>({
      key,
      fileName: file.name,
      bytesSent: 0,
      bytesTotal: file.size,
      state: 'uploading',
    })
    // A previous row for this file (an errored or finished attempt)
    // gives way to this one.
    const existing = uploads.value.findIndex(u => u.key === key)
    if (existing === -1) uploads.value.push(entry)
    else uploads.value.splice(existing, 1, entry)

    // Whatever instance still sits under this key (the row just replaced)
    // is aborted before the new upload takes over, so its callbacks can
    // never fire a second navigation.
    liveUploads.get(key)?.abort().catch(() => {})

    let headerId: string | null = null
    let upload: Upload
    const options = {
      ...buildTusOptions(file, config.public.apiUrl as string, tracingHeaders()),
      onProgress: (bytesSent: number, bytesTotal: number) => {
        entry.bytesSent = bytesSent
        entry.bytesTotal = bytesTotal
      },
      // The completing PATCH carries the new import's id.
      onAfterResponse: (_req: HttpRequest, res: HttpResponse) => {
        const id = res.getHeader('Gyver-Import-Id')
        if (id) headerId = id
      },
      onSuccess: () => { void finish(entry, headerId, upload) },
      onError: (error: Error | DetailedError) => { fail(entry, error) },
    }
    upload = new Upload(file, options)
    liveUploads.set(key, upload)

    // Re-selecting the same file continues where the last attempt stopped
    // (the fingerprint is stored); a first attempt finds nothing and just
    // starts. On load nothing is auto-resumed — the user re-chooses.
    upload
      .findPreviousUploads()
      .then((previous) => {
        if (previous[0]) upload.resumeFromPreviousUpload(previous[0])
      })
      .catch(() => {})
      .finally(() => { upload.start() })
  }

  function pause(key: string): void {
    const entry = entryOf(key)
    if (!entry || entry.state !== 'uploading') return
    entry.state = 'paused'
    void liveUploads.get(key)?.abort().catch(() => {})
  }

  function resume(key: string): void {
    const entry = entryOf(key)
    if (!entry || entry.state !== 'paused') return
    entry.state = 'uploading'
    liveUploads.get(key)?.start()
  }

  /** Drops a row and stops its transfer (the backend has no tus termination extension). */
  function cancel(key: string): void {
    const index = uploads.value.findIndex(u => u.key === key)
    if (index === -1) return
    const upload = liveUploads.get(key)
    if (upload) {
      void upload.abort().catch(() => {})
      liveUploads.delete(key)
    }
    uploads.value.splice(index, 1)
  }

  return { uploads, start, pause, resume, cancel }
}
