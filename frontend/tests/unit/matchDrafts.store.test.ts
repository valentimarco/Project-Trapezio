import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useMatchDraftsStore } from '../../app/stores/matchDrafts'
import { matchDraftKey, type MatchDraft } from '../../app/utils/matchDraft'

class MemoryStorage {
  private data = new Map<string, string>()
  get length() { return this.data.size }
  getItem(k: string) { return this.data.get(k) ?? null }
  setItem(k: string, v: string) { this.data.set(k, v) }
  removeItem(k: string) { this.data.delete(k) }
  key(i: number) { return [...this.data.keys()][i] ?? null }
}

const draft: MatchDraft = { version: 1, mode: 'merge', merge: { id: 'm2', label: 'Beta' } }

describe('matchDrafts store', () => {
  beforeEach(() => {
    Object.defineProperty(globalThis, 'localStorage', { value: new MemoryStorage(), configurable: true })
    setActivePinia(createPinia())
  })

  it('writes a draft through to localStorage the moment it is set', () => {
    useMatchDraftsStore().set('i1', 'm1', draft)
    expect(JSON.parse(localStorage.getItem(matchDraftKey('i1', 'm1'))!)).toMatchObject({ mode: 'merge', merge: { id: 'm2' } })
  })

  it('a delayed set keeps the store current and writes storage only on persist', () => {
    const store = useMatchDraftsStore()
    store.set('i1', 'm1', draft, false)
    expect(store.get('i1', 'm1')).toEqual(draft)
    expect(localStorage.getItem(matchDraftKey('i1', 'm1'))).toBeNull()
    store.persist('i1', 'm1')
    expect(localStorage.getItem(matchDraftKey('i1', 'm1'))).not.toBeNull()
  })

  it('hydrates from storage after a reload (new pinia) and keeps the in-memory copy afterwards', () => {
    useMatchDraftsStore().set('i1', 'm1', draft)
    setActivePinia(createPinia())
    const store = useMatchDraftsStore()
    expect(store.hydrate('i1', 'm1')).toMatchObject({ mode: 'merge' })
    store.set('i1', 'm1', { version: 1 }, false)
    expect(store.hydrate('i1', 'm1')).toEqual({ version: 1 })
  })

  it('clear removes one draft, clearImport every draft of the import only', () => {
    const store = useMatchDraftsStore()
    store.set('i1', 'm1', draft)
    store.set('i1', 'm2', draft)
    store.set('i2', 'm1', draft)
    store.clear('i1', 'm1')
    expect(store.get('i1', 'm1')).toBeNull()
    expect(localStorage.getItem(matchDraftKey('i1', 'm2'))).not.toBeNull()
    store.clearImport('i1')
    expect(store.get('i1', 'm2')).toBeNull()
    expect(localStorage.getItem(matchDraftKey('i1', 'm2'))).toBeNull()
    expect(localStorage.getItem(matchDraftKey('i2', 'm1'))).not.toBeNull()
  })
})
