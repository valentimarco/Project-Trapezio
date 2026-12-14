<script setup lang="ts">
import type { AccordionItem } from '@nuxt/ui'
import type { CatalogField } from '~/types'

/**
 * The field catalogue from `GET /invoice-templates/catalog`, grouped by the
 * contract's group order. Each entry is a button that inserts its marker at
 * the editor cursor.
 */
const props = defineProps<{
  catalog: CatalogField[]
  loading?: boolean
}>()

const emit = defineEmits<{ insert: [field: CatalogField] }>()

const GROUP_ORDER: CatalogField['group'][] = ['agency', 'client', 'invoice', 'placement', 'candidate', 'subscription']
const GROUP_LABELS: Record<string, string> = {
  agency: 'Agency',
  client: 'Client',
  invoice: 'Invoice',
  placement: 'Placement',
  candidate: 'Candidate',
  subscription: 'Subscription',
}

interface CatalogGroupItem extends AccordionItem {
  value: string
  fields: CatalogField[]
}

const groups = computed<CatalogGroupItem[]>(() =>
  GROUP_ORDER
    .map(group => ({
      value: group,
      label: GROUP_LABELS[group] ?? group,
      fields: props.catalog.filter(field => field.group === group),
    }))
    .filter(item => item.fields.length > 0),
)

const openGroups = ref<string[]>([])
watch(groups, (next) => {
  if (openGroups.value.length === 0 && next.length > 0) {
    openGroups.value = next.map(item => item.value)
  }
}, { immediate: true })
</script>

<template>
  <UCard title="Field catalogue">
    <div v-if="loading && catalog.length === 0" class="flex flex-col gap-2">
      <USkeleton class="h-8 w-full" />
      <USkeleton class="h-8 w-full" />
    </div>

    <UEmpty
      v-else-if="groups.length === 0"
      icon="i-lucide-braces"
      title="No fields available"
    />

    <UAccordion
      v-else
      v-model="openGroups"
      type="multiple"
      :items="groups"
    >
      <template #body="{ item }">
        <div class="flex flex-col gap-1">
          <UButton
            v-for="field in (item as CatalogGroupItem).fields"
            :key="field.key"
            color="neutral"
            variant="ghost"
            block
            class="justify-start"
            :label="field.label"
            @click="emit('insert', field)"
          />
        </div>
      </template>
    </UAccordion>
  </UCard>
</template>
