<script setup lang="ts">
import type { Rule } from '~/types'
import { describeRules } from '~/utils/rules'

/**
 * The plain sentence under the blocks, read from the draft only (never from
 * a server evaluation).
 */

const props = defineProps<{
  clientName: string
  rules: Rule[]
}>()

const sentence = computed(() => describeRules(props.clientName, props.rules))
</script>

<template>
  <UAlert
    color="neutral"
    icon="i-lucide-info"
    :description="sentence"
  />
</template>
