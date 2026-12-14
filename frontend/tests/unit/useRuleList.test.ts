import { describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import type { Rule } from '../../app/types'
import { useRuleDnd } from '../../app/composables/useRuleDnd'
import { useRuleList } from '../../app/composables/useRuleList'

function block(id: string): Rule {
  return { id, type: 'require_po' }
}

describe('useRuleDnd onMove', () => {
  it('calls onMove with the source and clamped target indices', () => {
    const rules = ref<Rule[]>([block('a'), block('b'), block('c')])
    const onMove = vi.fn()
    const dnd = useRuleDnd(rules, onMove)

    dnd.dragStart(2)
    dnd.drop(0)
    expect(onMove).toHaveBeenLastCalledWith(2, 0)

    dnd.dragStart(0)
    dnd.drop(99)
    expect(onMove).toHaveBeenLastCalledWith(0, 2)

    dnd.dragStart(1)
    dnd.drop(-5)
    expect(onMove).toHaveBeenLastCalledWith(1, 0)
    expect(onMove).toHaveBeenCalledTimes(3)
  })

  it('does nothing for a drop onto itself, without a drag, or on an empty list', () => {
    const rules = ref<Rule[]>([block('a'), block('b')])
    const onMove = vi.fn()
    const dnd = useRuleDnd(rules, onMove)

    dnd.drop(0)
    dnd.dragStart(1)
    dnd.drop(1)
    dnd.dragEnd()

    const empty = ref<Rule[]>([])
    const emptyMove = vi.fn()
    const emptyDnd = useRuleDnd(empty, emptyMove)
    emptyDnd.dragStart(0)
    emptyDnd.drop(0)

    expect(onMove).not.toHaveBeenCalled()
    expect(emptyMove).not.toHaveBeenCalled()
  })
})

describe('useRuleList moves clear server errors', () => {
  const error = { 1: { emails: 'At least one courtesy email is required' } }

  it('a drag move (the DnD path) reorders and clears server errors', () => {
    const list = useRuleList([block('a'), block('b'), block('c')])
    list.setErrors(error)
    list.dnd.dragStart(1)
    list.dnd.drop(0)
    expect(list.rules.value.map(rule => rule.id)).toEqual(['b', 'a', 'c'])
    expect(list.serverErrors.value).toEqual({})
  })

  it('a button move (the up/down path) reorders and clears server errors', () => {
    const list = useRuleList([block('a'), block('b'), block('c')])
    list.setErrors(error)
    expect(list.move(0, 2)).toBe(true)
    expect(list.rules.value.map(rule => rule.id)).toEqual(['b', 'c', 'a'])
    expect(list.serverErrors.value).toEqual({})
  })

  it('a drop onto itself leaves errors in place because no move happened', () => {
    const list = useRuleList([block('a'), block('b')])
    list.setErrors(error)
    list.dnd.dragStart(1)
    list.dnd.drop(1)
    expect(list.rules.value.map(rule => rule.id)).toEqual(['a', 'b'])
    expect(list.serverErrors.value).toEqual(error)
  })
})
