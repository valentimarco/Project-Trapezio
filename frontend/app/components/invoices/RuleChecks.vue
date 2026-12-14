<script setup lang="ts">
import type { RuleCheck } from '~/types'

/**
 * The invoice's rule checks, exactly as the backend evaluated them: each
 * check's pass/fail flag chooses the icon and each message is displayed
 * verbatim (the built-in `client_configured` check uses its design label).
 */
defineProps<{
  checks?: RuleCheck[]
}>()

function checkLabel(check: RuleCheck): string {
  return check.type === 'client_configured' ? 'Billing rules configured' : check.message
}
</script>

<template>
  <UCard title="Rule checks">
    <ul v-if="checks && checks.length > 0" class="flex flex-col gap-2">
      <li
        v-for="(check, index) in checks"
        :key="check.rule_id ?? `check-${index}`"
        class="flex items-start gap-2 text-sm"
      >
        <UIcon
          :name="check.passed ? 'i-lucide-check' : 'i-lucide-x'"
          :class="check.passed ? 'mt-0.5 size-4 shrink-0 text-success' : 'mt-0.5 size-4 shrink-0 text-error'"
        />
        <span>{{ checkLabel(check) }}</span>
      </li>
    </ul>
    <p v-else class="text-sm text-muted">
      No rule checks
    </p>
  </UCard>
</template>
