import { ref, type Ref } from 'vue'
import type { Rule } from '~/types'

/**
 * The drag-and-drop adapter for the ordered rule blocks: native HTML5
 * events only (no library). `dragStart` remembers the source index,
 * `dragOver` accepts the drop, and `drop` calls `onMove` (the tab's single
 * move function, shared with the up/down buttons) with the clamped indices.
 * Up/down remain the keyboard path.
 */

/** The clamped target index for dropping `from` onto `to`; null for no source or an empty list. */
export function dropIndex(from: number | null, to: number, length: number): number | null {
  if (from === null || length <= 0) return null
  if (!Number.isInteger(from) || from < 0 || from >= length) return null
  return Math.max(0, Math.min(length - 1, to))
}

export function useRuleDnd(rules: Ref<Rule[]>, onMove: (from: number, to: number) => void) {
  const dragging = ref<number | null>(null)
  const over = ref<number | null>(null)

  function dragStart(index: number, event?: DragEvent): void {
    dragging.value = index
    if (event?.dataTransfer) {
      event.dataTransfer.effectAllowed = 'move'
      event.dataTransfer.setData('text/plain', String(index))
    }
  }

  function dragOver(index: number, event?: DragEvent): void {
    event?.preventDefault()
    over.value = index
  }

  function drop(index: number, event?: DragEvent): void {
    event?.preventDefault()
    const from = dragging.value
    dragging.value = null
    over.value = null
    const target = dropIndex(from, index, rules.value.length)
    if (from === null || target === null || target === from) return
    onMove(from, target)
  }

  function dragEnd(): void {
    dragging.value = null
    over.value = null
  }

  return { dragging, over, dragStart, dragOver, drop, dragEnd }
}
