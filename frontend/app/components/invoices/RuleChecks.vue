<script setup lang="ts">
import type { RuleCheck } from '~/types'
import { ruleCheckLine } from '~/utils/invoice'

/**
 * The invoice's rule checks, exactly as the backend evaluated them: each
 * check's pass/fail flag chooses the icon and every message is displayed
 * verbatim, including `client_configured`'s own "configured" or
 * "not configured" sentence.
 */
const props = defineProps<{
  checks?: RuleCheck[]
}>()

const rows = computed(() => (props.checks ?? []).map((check, index) => ({
  key: check.rule_id ?? `check-${index}`,
  ...ruleCheckLine(check),
})))
</script>

<template>
  <UCard title="Rule checks">
    <ul v-if="rows.length > 0" class="flex flex-col gap-2">
      <li
        v-for="row in rows"
        :key="row.key"
        class="flex items-start gap-2 text-sm"
      >
        <UIcon
          :name="row.icon === 'check' ? 'i-lucide-check' : 'i-lucide-x'"
          :class="row.icon === 'check' ? 'mt-0.5 size-4 shrink-0 text-success' : 'mt-0.5 size-4 shrink-0 text-error'"
        />
        <span>{{ row.text }}</span>
      </li>
    </ul>
    <p v-else class="text-sm text-muted">
      No rule checks
    </p>
  </UCard>
</template>
