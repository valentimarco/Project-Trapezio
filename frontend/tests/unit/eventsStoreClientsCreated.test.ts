import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useEventsStore } from '../../app/stores/events'
import type { GyverEvent } from '../../app/utils/eventRouting'
import type { WireNotification } from '../../app/utils/notificationKinds'

/**
 * The `clients_created` side of the events store: the flow page's "N new
 * clients need billing rules" alert reads it, and the per-import stream
 * replays its own history, so a replayed notification must fill it too.
 */

let seq = 0

function n(
  kind: WireNotification['kind'],
  payload: Record<string, unknown>,
  importId: string | null,
  id = `0193f000-0000-7000-8000-${(++seq).toString().padStart(12, '0')}`,
): GyverEvent {
  return {
    type: 'notification',
    id,
    data: { id, kind, import_job_id: importId, title: 't', payload, read_at: null, created_at: '2026-12-14T10:00:00Z' },
  }
}

describe('useEventsStore clientsCreated', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
  })

  it('records the last clients_created payload per import', () => {
    const s = useEventsStore()
    s.ingest(n('clients_created', { import_job_id: 'I1', client_ids: ['c1'], count: 1 }, 'I1'))
    s.ingest(n('clients_created', { import_job_id: 'I2', client_ids: ['c2', 'c3'], count: 2 }, 'I2'))
    s.ingest(n('clients_created', { import_job_id: 'I1', client_ids: ['c1', 'c4'], count: 2 }, 'I1'))

    expect(s.clientsCreated('I1')).toEqual({ client_ids: ['c1', 'c4'], count: 2 })
    expect(s.clientsCreated('I2')).toEqual({ client_ids: ['c2', 'c3'], count: 2 })
    expect(s.clientsCreated('unknown')).toBeUndefined()
  })

  it('keeps a replayed clients_created notification', () => {
    const s = useEventsStore()
    s.lastSeenId = '0193f000-0000-7000-8000-000000000005'
    s.ingest(n('clients_created', { import_job_id: 'I1', client_ids: ['c1'], count: 1 }, 'I1', '0193f000-0000-7000-8000-000000000004'))
    expect(s.clientsCreated('I1')).toEqual({ client_ids: ['c1'], count: 1 })
  })

  it('ignores malformed payloads and other kinds', () => {
    const s = useEventsStore()
    s.ingest(n('completed', { import_job_id: 'I1' }, 'I1'))
    s.ingest(n('clients_created', { import_job_id: 'I1', client_ids: 'nope', count: 2 }, 'I1'))
    s.ingest(n('clients_created', { import_job_id: 'I1', client_ids: ['c1'], count: 'two' }, 'I1'))
    expect(s.clientsCreated('I1')).toBeUndefined()
  })
})
