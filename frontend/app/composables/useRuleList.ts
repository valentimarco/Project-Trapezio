import { ref, type Ref } from 'vue'
import type { Rule, RuleType } from '~/types'
import { moveRule, newRule } from '~/utils/rules'
import { useRuleDnd } from '~/composables/useRuleDnd'

/**
 * The draft list of the Rules tab with its server field errors. One `move`
 * owns both the reorder (immutable `moveRule`) and clearing stale
 * index-keyed server errors; the up/down buttons and native drag-and-drop
 * both go through it.
 */

export interface RuleList {
  rules: Ref<Rule[]>
  serverErrors: Ref<Record<number, Record<string, string>>>
  clearErrors: () => void
  setErrors: (errors: Record<number, Record<string, string>>) => void
  add: (type: RuleType) => number
  remove: (index: number) => void
  move: (from: number, to: number) => boolean
  dnd: ReturnType<typeof useRuleDnd>
}

export function useRuleList(initial: Rule[] = []): RuleList {
  const rules = ref<Rule[]>(initial)
  const serverErrors = ref<Record<number, Record<string, string>>>({})

  function clearErrors(): void {
    serverErrors.value = {}
  }

  function setErrors(errors: Record<number, Record<string, string>>): void {
    serverErrors.value = errors
  }

  function add(type: RuleType): number {
    rules.value = [...rules.value, newRule(type)]
    clearErrors()
    return rules.value.length - 1
  }

  function remove(index: number): void {
    rules.value = rules.value.filter((_, i) => i !== index)
    clearErrors()
  }

  function move(from: number, to: number): boolean {
    const next = moveRule(rules.value, from, to)
    if (next === rules.value) return false
    rules.value = next
    clearErrors()
    return true
  }

  const dnd = useRuleDnd(rules, move)

  return { rules, serverErrors, clearErrors, setErrors, add, remove, move, dnd }
}
