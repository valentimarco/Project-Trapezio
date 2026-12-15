<script setup lang="ts">
export type ReviewKind = 'plan' | 'matches' | 'conflicts' | 'report'

/**
 * The slot the review components land in (Tasks 10-13): until they exist
 * it names the review that will appear, chosen by `reviewFor(status)`.
 */
const props = defineProps<{
  kind: ReviewKind | null
}>()

const meta = computed(() => {
  switch (props.kind) {
    case 'plan':
      return { icon: 'i-lucide-clipboard-list', title: 'Plan review', description: 'The sheet plans will appear here once profiling finishes.' }
    case 'matches':
      return { icon: 'i-lucide-users', title: 'Matches and rows review', description: 'Match decisions and rows needing review will appear here.' }
    case 'conflicts':
      return { icon: 'i-lucide-git-compare', title: 'Conflicts review', description: 'The database vs file conflicts will appear here.' }
    case 'report':
      return { icon: 'i-lucide-file-check-2', title: 'Import report', description: 'The import report will appear here.' }
    default:
      return { icon: 'i-lucide-hourglass', title: 'No review open', description: 'The review for this step appears here when the import needs you.' }
  }
})
</script>

<template>
  <UEmpty :icon="meta.icon" :title="meta.title" :description="meta.description" />
</template>
