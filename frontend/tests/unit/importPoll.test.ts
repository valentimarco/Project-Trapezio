import { describe, expect, it } from 'vitest'
import { shouldPollImport } from '../../app/utils/importPoll'

describe('shouldPollImport', () => {
  it('polls every status the pipeline leaves by itself', () => {
    for (const status of ['uploaded', 'profiling', 'splitting', 'processing', 'resolving', 'diffing', 'commit_queued', 'committing']) {
      expect(shouldPollImport(status), status).toBe(true)
    }
  })

  it('does not poll a human step or a finished import', () => {
    for (const status of ['awaiting_review', 'awaiting_matches', 'awaiting_commit', 'completed', 'failed', 'cancelled']) {
      expect(shouldPollImport(status), status).toBe(false)
    }
    expect(shouldPollImport(undefined)).toBe(false)
  })
})
