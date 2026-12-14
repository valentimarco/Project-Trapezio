/**
 * The submit path shared by the Save button and the form's Enter handler:
 * when the Save predicate is false it does nothing (no request), and a
 * second submit while one save is running is ignored.
 */

export interface RulesSaveDeps {
  canSave: () => boolean
  save: () => Promise<void> | void
}

export function useRulesSave(deps: RulesSaveDeps): {
  submit: () => Promise<boolean>
  onSubmit: () => void
} {
  let running = false

  async function submit(): Promise<boolean> {
    if (running || !deps.canSave()) return false
    running = true
    try {
      await deps.save()
      return true
    } finally {
      running = false
    }
  }

  function onSubmit(): void {
    void submit()
  }

  return { submit, onSubmit }
}
