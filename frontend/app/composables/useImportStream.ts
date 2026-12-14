import { onBeforeUnmount, onMounted, toValue, watch, type MaybeRefOrGetter } from 'vue'
import { useEventsStore } from '~/stores/events'
import { parseFrame, type FrameKind, type GyverEvent } from '~/utils/eventRouting'

/**
 * The per-import SSE stream (`/events/jobs/{id}`): replays this import's
 * stored notifications, then follows it live. It feeds the same events
 * store as the global stream, so the stepper gets its stage history back
 * after a reload and the query cache is invalidated by the same routing
 * (the store's replay rule also drops duplicate toasts).
 */

export type ImportStreamFactory = (url: string) => EventSource | null

function defaultSource(url: string): EventSource | null {
  return typeof EventSource === 'undefined' ? null : new EventSource(url)
}

export interface ImportStreamHandle {
  close(): void
}

/** The import a frame belongs to; null for frames without one (`changed`). */
function frameImportId(event: GyverEvent): string | null {
  switch (event.type) {
    case 'notification': {
      if (event.data.import_job_id) return event.data.import_job_id
      const payload = event.data.payload
      if (typeof payload === 'object' && payload !== null) {
        const id = (payload as { import_job_id?: unknown }).import_job_id
        if (typeof id === 'string') return id
      }
      return null
    }
    case 'progress':
      return event.data.import_job_id
    case 'changed':
      return null
  }
}

/**
 * Opens the stream and returns a handle that closes it. `factory` replaces
 * `new EventSource` (tests, and nothing else); a missing `EventSource`
 * makes the stream a no-op. Malformed frames and other imports' frames are
 * ignored — never thrown.
 */
export function openImportStream(
  url: string,
  importId: string,
  ingest: (event: GyverEvent) => void,
  factory: ImportStreamFactory = defaultSource,
): ImportStreamHandle {
  const source = factory(url)
  if (!source) return { close() {} }

  let closed = false

  function onFrame(kind: FrameKind, frame: { data: unknown; lastEventId?: string }) {
    const event = parseFrame(kind, frame)
    if (!event) return
    const belongs = frameImportId(event)
    if (belongs !== null && belongs !== importId) return
    ingest(event)
  }

  source.addEventListener('notification', (ev: MessageEvent) => onFrame('notification', ev))
  source.addEventListener('progress', (ev: MessageEvent) => onFrame('progress', ev))
  source.addEventListener('changed', (ev: MessageEvent) => onFrame('changed', ev))

  return {
    close() {
      if (closed) return
      closed = true
      source.close()
    },
  }
}

/**
 * Opens the stream for the current import while the page is mounted and
 * reopens it when the id changes. Call from the flow page's setup.
 */
export function useImportStream(id: MaybeRefOrGetter<string>): void {
  const store = useEventsStore()
  const apiUrl = useRuntimeConfig().public.apiUrl

  let handle: ImportStreamHandle | null = null

  function close() {
    handle?.close()
    handle = null
  }

  function open() {
    close()
    const importId = toValue(id)
    if (!importId) return
    handle = openImportStream(
      `${apiUrl}/events/jobs/${encodeURIComponent(importId)}`,
      importId,
      event => { store.ingest(event, { history: true }) },
    )
  }

  onMounted(open)
  watch(() => toValue(id), open)
  onBeforeUnmount(close)
}
