<script setup lang="ts">
import type { TemplateField } from '~/types'
import { ApiError } from '~/utils/apiError'

/**
 * The template's live preview, under the editor: the current unsaved body is
 * rendered by the server (`POST /invoice-templates/preview`) with sample
 * values, and re-rendered a moment after every edit. Open by default; the
 * header bar folds it away and holds the Refresh button. The HTML is shown in a
 * fully sandboxed iframe (`sandbox=""`).
 */
const props = defineProps<{
  /** The serialized body (bare `data-field` markers) as it is right now. */
  body: string
  fields: TemplateField[]
}>()

const open = defineModel<boolean>('open', { default: true })

const { billing, unwrap } = useApi()

const html = ref<string | undefined>(undefined)
const loading = ref(false)
const error = ref('')
let requestId = 0

async function load(): Promise<void> {
  const current = ++requestId
  loading.value = true
  error.value = ''
  try {
    const request: { body_html: string; fields: TemplateField[] } = {
      body_html: props.body,
      fields: props.fields.map(field => ({ ...field })),
    }
    const response = await unwrap(billing.POST('/invoice-templates/preview', { body: request }))
    if (current !== requestId) return
    html.value = response.html
  } catch (err) {
    if (current !== requestId) return
    error.value = err instanceof ApiError ? err.ui.message : 'The request failed'
  } finally {
    if (current === requestId) loading.value = false
  }
}

// Render when it opens; while it is open,
// re-render shortly after every edit so the preview follows the text.
let timer: ReturnType<typeof setTimeout> | undefined

watch(open, (isOpen) => {
  if (timer) clearTimeout(timer)
  if (isOpen) void load()
}, { immediate: true })

watch([() => props.body, () => props.fields], () => {
  if (!open.value) return
  if (timer) clearTimeout(timer)
  timer = setTimeout(() => {
    timer = undefined
    void load()
  }, 600)
}, { deep: true })

onBeforeUnmount(() => {
  if (timer) clearTimeout(timer)
  requestId++
})
</script>

<template>
  <UCard :ui="{ header: 'p-0 sm:p-0', body: open ? '' : 'hidden' }">
    <template #header>
      <div class="flex items-center gap-2 px-4 py-2 sm:px-6">
        <button
          type="button"
          class="flex flex-1 cursor-pointer items-center gap-2 py-1 text-start"
          :aria-expanded="open"
          @click="open = !open"
        >
          <UIcon name="i-lucide-eye" class="size-4 text-muted" />
          <span class="font-semibold text-highlighted">Preview</span>
          <span class="text-sm text-muted">{{ open ? 'updates as you type' : 'hidden' }}</span>
        </button>
        <UButton
          v-if="open"
          color="neutral"
          variant="ghost"
          size="sm"
          icon="i-lucide-refresh-cw"
          label="Refresh"
          :loading="loading"
          @click="load"
        />
        <UButton
          color="neutral"
          variant="ghost"
          size="sm"
          :icon="open ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
          :aria-label="open ? 'Hide the preview' : 'Show the preview'"
          @click="open = !open"
        />
      </div>
    </template>

    <div class="flex flex-col gap-3">
      <UAlert
        v-if="error"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot render the preview"
        :description="error"
      />

      <USkeleton v-else-if="loading && html === undefined" class="h-[520px] w-full" />

      <iframe
        v-else-if="html !== undefined"
        sandbox=""
        :srcdoc="html"
        title="Template preview"
        class="h-[520px] w-full rounded-md bg-white ring ring-default"
      />
    </div>
  </UCard>
</template>
