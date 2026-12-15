import { describe, expect, it, vi } from 'vitest'
import type { ConflictDecisionInput, ConflictWithOwner, Match } from '../../app/types'
import { ApiError, toUiError } from '../../app/utils/apiError'
import { runBulkDecisions, type BulkDecisionDeps } from '../../app/utils/bulkDecisions'

function c(id: string, over: Partial<ConflictWithOwner> = {}): ConflictWithOwner {
  return {
    id,
    kind: 'db_vs_file',
    entity: 'candidate',
    entity_id: null,
    record_seq: null,
    import_match_id: null,
    field: 'candidate.role',
    db_value: 'Tech lead',
    file_value: 'Senior',
    options: null,
    chosen_value: null,
    source_rows: [],
    decision: null,
    decided_at: null,
    ...over,
  }
}

function deps(over: Partial<BulkDecisionDeps> = {}) {
  const items = [c('a'), c('b')]
  const sent: ConflictDecisionInput[][] = []
  const confirm = vi.fn(async () => true)
  const toast = { add: vi.fn() }
  const onActionError = vi.fn()
  const refresh = vi.fn()
  const send = vi.fn(async (chunk: ConflictDecisionInput[]) => {
    sent.push(chunk)
  })
  const fetchAll = vi.fn(async () => ({ items, total: items.length }))
  const base: BulkDecisionDeps = {
    fetchAll,
    send,
    confirm,
    toast,
    onActionError,
    refresh,
    chunkSize: 500,
    ...over,
  }
  return { base, items, sent, confirm, toast, onActionError, refresh, send, fetchAll }
}

describe('runBulkDecisions', () => {
  it('confirms with the decision count and replacement warning, then sends every decision', async () => {
    const d = deps()
    const result = await runBulkDecisions({
      group: { field: 'candidate.role', entity: 'candidate' },
      decision: 'keep_db',
    }, d.base)

    expect(d.confirm).toHaveBeenCalledTimes(1)
    expect(d.confirm).toHaveBeenCalledWith({
      title: 'Keep the database values',
      description: 'Apply keep database to 2 conflicts of candidate.role? This replaces any individual decision you already made on these conflicts.',
      confirmLabel: 'Apply',
    })
    expect(d.sent).toEqual([[
      { conflict_id: 'a', decision: 'keep_db' },
      { conflict_id: 'b', decision: 'keep_db' },
    ]])
    expect(d.toast.add).toHaveBeenCalledWith({ title: 'Applied keep database to 2 conflicts', color: 'success' })
    expect(d.onActionError).not.toHaveBeenCalled()
    expect(d.refresh).toHaveBeenCalledTimes(1)
    expect(result).toMatchObject({ applied: 2, total: 2 })
  })

  it('names the client and uses the singular when there is one conflict', async () => {
    const owned = c('a', {
      owner: {
        label: 'Acme',
        client_id: 'cl1',
        client_name: 'Acme',
        candidate_name: null,
        signed_at: null,
        started_at: null,
      },
    })
    const d = deps({ fetchAll: async () => ({ items: [owned], total: 1 }) })
    await runBulkDecisions({
      group: { field: 'candidate.role', entity: 'candidate' },
      decision: 'take_file',
      client: { id: 'cl1', label: 'Acme' },
    }, d.base)
    expect(d.confirm).toHaveBeenCalledWith(expect.objectContaining({
      title: 'Take the file values',
      description: 'Apply take file to 1 conflict of candidate.role for Acme? This replaces any individual decision you already made on these conflicts.',
    }))
  })

  it('reports a partial failure as "Applied X of Y…"', async () => {
    let calls = 0
    const d = deps({
      chunkSize: 1,
      send: vi.fn(async () => {
        calls++
        if (calls === 2) throw new Error('boom')
      }),
    })
    const result = await runBulkDecisions({
      group: { field: 'candidate.role', entity: 'candidate' },
      decision: 'keep_db',
    }, d.base)

    expect(d.toast.add).toHaveBeenCalledWith({
      title: 'Applied 1 of 2 decisions, then: boom',
      color: 'error',
    })
    expect(d.onActionError).not.toHaveBeenCalled()
    expect(d.refresh).toHaveBeenCalledTimes(1)
    expect(result).toMatchObject({ applied: 1, total: 2 })
  })

  it('a cancelled confirm sends nothing and does not refresh', async () => {
    const d = deps({ confirm: vi.fn(async () => false) })
    await runBulkDecisions({
      group: { field: 'candidate.role', entity: 'candidate' },
      decision: 'keep_db',
    }, d.base)

    expect(d.send).not.toHaveBeenCalled()
    expect(d.refresh).not.toHaveBeenCalled()
    expect(d.toast.add).not.toHaveBeenCalled()
    expect(d.onActionError).not.toHaveBeenCalled()
  })

  it('a wrong_state chunk error also calls onActionError in addition to the partial message', async () => {
    const wrongState = new ApiError(409, toUiError(409, {
      error: {
        code: 'wrong_state',
        message: '',
        details: { status: 'awaiting_matches' },
      },
    }))
    let calls = 0
    const d = deps({
      chunkSize: 1,
      send: vi.fn(async () => {
        calls++
        if (calls === 2) throw wrongState
      }),
    })
    await runBulkDecisions({
      group: { field: 'candidate.role', entity: 'candidate' },
      decision: 'keep_db',
    }, d.base)

    expect(d.toast.add).toHaveBeenCalledWith({
      title: 'Applied 1 of 2 decisions, then: This import is now awaiting matches',
      color: 'error',
    })
    expect(d.onActionError).toHaveBeenCalledWith(wrongState)
    expect(d.refresh).toHaveBeenCalledTimes(1)
  })

  it('an empty target toasts and skips the confirm and send', async () => {
    const d = deps({ fetchAll: async () => ({ items: [c('a', { kind: 'within_file' })], total: 1 }) })
    await runBulkDecisions({
      group: { field: 'candidate.role', entity: 'candidate' },
      decision: 'keep_db',
    }, d.base)
    expect(d.confirm).not.toHaveBeenCalled()
    expect(d.send).not.toHaveBeenCalled()
    expect(d.toast.add).toHaveBeenCalledWith({ title: 'Nothing to apply', color: 'neutral' })
  })
})
