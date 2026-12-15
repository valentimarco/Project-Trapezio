import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  MATCH_DRAFT_VERSION,
  clearImportMatchDrafts,
  clearMatchDraft,
  matchDraftKey,
  readMatchDraft,
  writeMatchDraft,
  type MatchDraft,
} from '../../app/utils/matchDraft'

/**
 * The persisted per-match draft: versioned JSON under
 * `gyver.matchDraft.<importId>.<matchId>`, tolerant of corrupted or foreign
 * data and of a missing or throwing localStorage. It never throws.
 */

const IMPORT = '00000000-0000-7000-8000-000000000011'
const MATCH = '00000000-0000-7000-8000-000000000001'

function sampleDraft(): MatchDraft {
  return {
    version: MATCH_DRAFT_VERSION,
    suggestion: 'existing:E1',
    link: { id: 'E1', label: 'Acme S.p.A.' },
    merge: { id: 'M2', label: 'Acme Italia' },
    create: {
      open: true,
      values: {
        name: 'ACME spa',
        fee_percentage: '15.50',
        courtesy_emails: ['ops@acme.it', 'billing@acme.it'],
        requires_po: true,
      },
    },
  }
}

function throwingStorage() {
  return {
    get length(): number { throw new Error('blocked') },
    getItem(): string | null { throw new Error('blocked') },
    setItem(): void { throw new Error('blocked') },
    removeItem(): void { throw new Error('blocked') },
    clear(): void { throw new Error('blocked') },
    key(): string | null { throw new Error('blocked') },
  } as unknown as Storage
}

afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
})

describe('matchDraftKey', () => {
  it('keys drafts per import and match', () => {
    expect(matchDraftKey('I1', 'M1')).toBe('gyver.matchDraft.I1.M1')
    expect(matchDraftKey(IMPORT, MATCH)).toBe(`gyver.matchDraft.${IMPORT}.${MATCH}`)
  })
})

describe('match draft read/write/clear', () => {
  it('round-trips every field as versioned JSON', () => {
    const draft = sampleDraft()
    writeMatchDraft(IMPORT, MATCH, draft)

    expect(readMatchDraft(IMPORT, MATCH)).toEqual(draft)
    const raw = localStorage.getItem(matchDraftKey(IMPORT, MATCH))
    expect(raw).not.toBeNull()
    expect(JSON.parse(raw!)).toMatchObject({ version: 1 })
  })

  it('keeps drafts of different matches apart', () => {
    const one = { version: MATCH_DRAFT_VERSION, link: { id: 'E1', label: 'Acme' } } satisfies MatchDraft
    const two = { version: MATCH_DRAFT_VERSION, merge: { id: 'M2', label: 'Beta' } } satisfies MatchDraft
    writeMatchDraft(IMPORT, 'M1', one)
    writeMatchDraft(IMPORT, 'M2', two)

    expect(readMatchDraft(IMPORT, 'M1')).toEqual(one)
    expect(readMatchDraft(IMPORT, 'M2')).toEqual(two)
  })

  it('clear removes one match draft and is safe when absent', () => {
    writeMatchDraft(IMPORT, MATCH, sampleDraft())
    clearMatchDraft(IMPORT, MATCH)
    expect(readMatchDraft(IMPORT, MATCH)).toBeNull()
    expect(() => clearMatchDraft(IMPORT, MATCH)).not.toThrow()
  })

  it('clearImportMatchDrafts removes only that import', () => {
    writeMatchDraft(IMPORT, 'M1', sampleDraft())
    writeMatchDraft(IMPORT, 'M2', sampleDraft())
    writeMatchDraft('OTHER', 'M1', sampleDraft())
    localStorage.setItem('unrelated', 'keep')

    clearImportMatchDrafts(IMPORT)

    expect(readMatchDraft(IMPORT, 'M1')).toBeNull()
    expect(readMatchDraft(IMPORT, 'M2')).toBeNull()
    expect(readMatchDraft('OTHER', 'M1')).toEqual(sampleDraft())
    expect(localStorage.getItem('unrelated')).toBe('keep')
  })
})

describe('tolerant parsing', () => {
  it('returns null for missing, corrupt or foreign JSON', () => {
    expect(readMatchDraft(IMPORT, MATCH)).toBeNull()

    localStorage.setItem(matchDraftKey(IMPORT, MATCH), '{not json')
    expect(readMatchDraft(IMPORT, MATCH)).toBeNull()

    for (const foreign of [
      JSON.stringify({ foo: 'bar' }),
      JSON.stringify({ version: 2, link: { id: 'E1', label: 'Acme' } }),
      JSON.stringify(['not', 'an', 'object']),
      JSON.stringify('a string'),
      JSON.stringify(null),
    ]) {
      localStorage.setItem(matchDraftKey(IMPORT, MATCH), foreign)
      expect(readMatchDraft(IMPORT, MATCH)).toBeNull()
    }
  })

  it('drops malformed fields but keeps the valid ones', () => {
    localStorage.setItem(matchDraftKey(IMPORT, MATCH), JSON.stringify({
      version: MATCH_DRAFT_VERSION,
      suggestion: 42,
      link: { id: 7, label: 'bad' },
      merge: { id: 'M2', label: 'Acme Italia' },
      create: { open: 'yes', values: { name: 'ACME', bad: { nested: true }, tags: ['a', 2] } },
    }))

    expect(readMatchDraft(IMPORT, MATCH)).toEqual({
      version: MATCH_DRAFT_VERSION,
      merge: { id: 'M2', label: 'Acme Italia' },
    })
  })
})

describe('storage failures', () => {
  it('never throws when storage is missing (SSR / unavailable)', () => {
    vi.stubGlobal('localStorage', undefined)
    expect(() => writeMatchDraft(IMPORT, MATCH, sampleDraft())).not.toThrow()
    expect(readMatchDraft(IMPORT, MATCH)).toBeNull()
    expect(() => clearMatchDraft(IMPORT, MATCH)).not.toThrow()
    expect(() => clearImportMatchDrafts(IMPORT)).not.toThrow()
  })

  it('never throws when storage methods throw', () => {
    const storage = throwingStorage()
    expect(() => writeMatchDraft(IMPORT, MATCH, sampleDraft(), storage)).not.toThrow()
    expect(readMatchDraft(IMPORT, MATCH, storage)).toBeNull()
    expect(() => clearMatchDraft(IMPORT, MATCH, storage)).not.toThrow()
    expect(() => clearImportMatchDrafts(IMPORT, storage)).not.toThrow()
  })
})

describe('draft mode', () => {
  it('round-trips the open panel and ignores an unknown mode', () => {
    expect(parseMatchDraft('{"version":1,"mode":"merge"}')).toEqual({ version: 1, mode: 'merge' })
    expect(parseMatchDraft('{"version":1,"mode":"nope","suggestion":"existing:x"}')).toEqual({ version: 1, suggestion: 'existing:x' })
  })
})
