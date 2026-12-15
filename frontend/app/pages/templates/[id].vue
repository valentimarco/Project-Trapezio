<script setup lang="ts">
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import type { BreadcrumbItem, EditorCustomHandlers, EditorToolbarItem } from '@nuxt/ui'
import type { Editor } from '@tiptap/vue-3'
import type { CatalogField, InvoiceTemplate, TemplateField } from '~/types'
import { ApiError } from '~/utils/apiError'
import { qk } from '~/utils/queryKeys'
import { insertField, safeImageUrl, TEMPLATE_IMAGE_OPTIONS, templateExtensions } from '~/utils/templateEditor'
import { applySaved, isTemplateDirty, seedBaseline, type TemplateBaseline } from '~/utils/templateDraft'
import {
  mentionItems,
  serializeFields,
  usedFieldKeys,
  validateTemplate,
} from '~/utils/templateHtml'

/**
 * Template editor (wireframe *Template · editor*), top to bottom: the title
 * bar (name, default, save), the UEditor with the custom fields and the field
 * catalogue beside it, and the live preview underneath.
 *
 * The server's `GET /invoice-templates/{id}` seeds a local draft once; a
 * background refetch never overwrites edits (the same local-authority rule
 * as the rules tab). Save sends exactly the strict `InvoiceTemplateInput`
 * body with the chips serialized back to bare `data-field` markers.
 */
const route = useRoute()
const id = computed(() => String(route.params.id))

const { billing, unwrap } = useApi()
const queryCache = useQueryCache()
const toast = useToast()

const LONG_STALE = 5 * 60 * 1000

const {
  data: template,
  error: templateError,
  isPending: templatePending,
} = useQuery<InvoiceTemplate, ApiError>({
  key: () => qk.templates.one(id.value),
  query: () => unwrap(billing.GET('/invoice-templates/{id}', { params: { path: { id: id.value } } })),
})

const { data: catalogData, isPending: catalogPending } = useQuery<{ items: CatalogField[] }>({
  key: qk.templates.catalog,
  staleTime: LONG_STALE,
  query: () => unwrap(billing.GET('/invoice-templates/catalog')),
})

const catalog = computed<CatalogField[]>(() => catalogData.value?.items ?? [])

// ---------------------------------------------------------------- local draft
const name = ref('')
const isDefault = ref(false)
const fields = ref<TemplateField[]>([])
const bodyHtml = ref('')

function blankBaseline(): TemplateBaseline {
  return { name: '', is_default: false, fields: [], body_html: '' }
}

const baseline = ref<TemplateBaseline>(blankBaseline())
const seededFor = ref<string | null>(null)

const serverErrors = ref<Record<string, string>>({})

function cloneFields(list: TemplateField[]): TemplateField[] {
  return list.map(field => ({ ...field }))
}

function resetDraft(): void {
  name.value = ''
  isDefault.value = false
  fields.value = []
  bodyHtml.value = ''
  baseline.value = blankBaseline()
  serverErrors.value = {}
  seededFor.value = null
}

function seedFrom(source: InvoiceTemplate): void {
  name.value = source.name
  isDefault.value = source.is_default
  fields.value = cloneFields(source.fields)
  bodyHtml.value = source.body_html
  baseline.value = seedBaseline(source)
  serverErrors.value = {}
  seededFor.value = source.id
}

// Seed once per template id; a background refetch (or the invalidation after
// a save) never overwrites local edits. A save updates only the baseline.
watch([id, () => template.value], ([nextId, source]) => {
  if (seededFor.value !== null && seededFor.value !== nextId) resetDraft()
  if (!source || source.id !== nextId) return
  if (seededFor.value === nextId) return
  seedFrom(source)
}, { immediate: true })

watch([name, isDefault, fields, bodyHtml], () => {
  if (Object.keys(serverErrors.value).length > 0) serverErrors.value = {}
}, { deep: true })

const serializedBody = computed(() => serializeFields(bodyHtml.value))

const editorRef = ref<{ editor?: Editor } | null>(null)

function currentBody(): string {
  const editor = editorRef.value?.editor
  if (editor && !editor.isDestroyed) return serializeFields(editor.getHTML())
  return serializedBody.value
}

const dirty = computed(() => isTemplateDirty({
  name: name.value,
  is_default: isDefault.value,
  fields: fields.value,
  body_html: bodyHtml.value,
}, baseline.value))

const clientErrors = computed(() => validateTemplate({
  name: name.value,
  body_html: serializedBody.value,
  fields: fields.value,
}))

const shownErrors = computed<Record<string, string>>(() => ({
  ...clientErrors.value,
  ...serverErrors.value,
}))

const defaultLocked = computed(() => baseline.value.is_default)

const saving = ref(false)
const canSave = computed(() =>
  dirty.value && !saving.value && Object.keys(clientErrors.value).length === 0,
)

function invalidateLists(): void {
  queryCache.invalidateQueries({ key: qk.templates.all as EntryKey })
  queryCache.invalidateQueries({ key: qk.clients.all as EntryKey })
}

async function save(): Promise<void> {
  if (saving.value || !canSave.value) return
  saving.value = true
  serverErrors.value = {}
  try {
    const response = await unwrap(billing.PUT('/invoice-templates/{id}', {
      params: { path: { id: id.value } },
      body: {
        name: name.value,
        body_html: currentBody(),
        fields: cloneFields(fields.value),
        is_default: isDefault.value,
      },
    }))
    queryCache.setQueryData(qk.templates.one(id.value) as EntryKey, response)
    invalidateLists()
    toast.add({ title: 'Template saved', color: 'success' })
    // Only the baseline moves to the response: the live body/editor stay
    // untouched so labels, selection and undo history are not reset.
    baseline.value = applySaved(baseline.value, response)
  } catch (err) {
    if (err instanceof ApiError) {
      if ((err.status === 400 || err.status === 422) && Object.keys(err.ui.fields).length > 0) {
        const mapped: Record<string, string> = {}
        const rest: string[] = []
        for (const [field, message] of Object.entries(err.ui.fields)) {
          if (field === 'name' || field === 'body_html' || field === 'fields') mapped[field] = message
          else rest.push(message)
        }
        if (rest.length > 0) {
          mapped.fields = mapped.fields ? `${mapped.fields} ${rest.join(' ')}` : rest.join(' ')
        }
        serverErrors.value = mapped
      } else {
        toast.add({ title: err.ui.message, color: 'error' })
      }
    } else {
      toast.add({ title: 'The request failed', color: 'error' })
    }
  } finally {
    saving.value = false
  }
}

function retry(): void {
  void queryCache.invalidateQueries({ key: qk.templates.one(id.value) as EntryKey })
}

const notFound = computed(() => templateError.value?.status === 404)

const breadcrumb = computed<BreadcrumbItem[]>(() => [
  { label: 'Templates', to: '/templates' },
  { label: name.value || template.value?.name || 'Template' },
])

// --------------------------------------------------------------------- editor
// UEditor adds the built-in StarterKit/Image/Mention list itself; Image is
// configured with allowBase64 so uploaded data-URL logos survive a parse.
const extensions = templateExtensions({ includeImage: false })

const fileInput = ref<HTMLInputElement | null>(null)
let pendingImageEditor: Editor | null = null

const customHandlers = {
  insertField: {
    canExecute: () => true,
    execute: (editor: Editor) => {
      const { $from } = editor.state.selection
      const before = $from.parent.textBetween(Math.max(0, $from.parentOffset - 1), $from.parentOffset, undefined, ' ')
      const needsSpace = before !== '' && before !== ' '
      return editor.chain().focus().insertContent(needsSpace ? ' {' : '{')
    },
    isActive: () => false,
  },
  insertCharges: {
    canExecute: () => true,
    execute: (editor: Editor) => editor.chain().focus().insertContent({ type: 'chargesBlock' }),
    isActive: () => false,
  },
  insertTable: {
    canExecute: (editor: Editor) => editor.can().insertTable(),
    execute: (editor: Editor) => editor.chain().focus().insertTable({ rows: 3, cols: 3, withHeaderRow: true }),
    isActive: (editor: Editor) => editor.isActive('table'),
  },
  imageUrl: {
    canExecute: () => true,
    execute: (editor: Editor) => {
      const raw = window.prompt('Image URL')
      if (raw === null) return editor.chain().focus()
      const src = safeImageUrl(raw)
      if (!src) {
        toast.add({ title: 'Only http(s) image URLs are allowed; upload the file instead', color: 'error' })
        return editor.chain().focus()
      }
      return editor.chain().focus().setImage({ src })
    },
    isActive: () => false,
  },
  imageUpload: {
    canExecute: () => true,
    execute: (editor: Editor) => {
      pendingImageEditor = editor
      fileInput.value?.click()
      return editor.chain().focus()
    },
    isActive: () => false,
  },
} satisfies EditorCustomHandlers

const toolbarItems = [
  [
    { kind: 'undo', icon: 'i-lucide-undo', tooltip: { text: 'Undo' } },
    { kind: 'redo', icon: 'i-lucide-redo', tooltip: { text: 'Redo' } },
  ],
  [
    { kind: 'mark', mark: 'bold', icon: 'i-lucide-bold', tooltip: { text: 'Bold' } },
    { kind: 'mark', mark: 'italic', icon: 'i-lucide-italic', tooltip: { text: 'Italic' } },
  ],
  [
    { kind: 'heading', level: 1, icon: 'i-lucide-heading-1', tooltip: { text: 'Heading 1' } },
    { kind: 'heading', level: 2, icon: 'i-lucide-heading-2', tooltip: { text: 'Heading 2' } },
  ],
  [
    { kind: 'textAlign', align: 'left', icon: 'i-lucide-align-left', tooltip: { text: 'Align left' } },
    { kind: 'textAlign', align: 'center', icon: 'i-lucide-align-center', tooltip: { text: 'Align center' } },
    { kind: 'textAlign', align: 'right', icon: 'i-lucide-align-right', tooltip: { text: 'Align right' } },
  ],
  [
    { kind: 'bulletList', icon: 'i-lucide-list', tooltip: { text: 'Bullet list' } },
    { kind: 'insertTable', icon: 'i-lucide-table', tooltip: { text: 'Insert table' } },
    {
      icon: 'i-lucide-image',
      tooltip: { text: 'Image' },
      content: { align: 'end' },
      items: [
        { kind: 'imageUrl', label: 'From URL…', icon: 'i-lucide-link' },
        { kind: 'imageUpload', label: 'Upload image', icon: 'i-lucide-upload' },
      ],
    },
  ],
  [
    { kind: 'insertField', icon: 'i-lucide-braces', tooltip: { text: 'Insert field' } },
    { kind: 'insertCharges', icon: 'i-lucide-receipt-text', tooltip: { text: 'Insert charges table' } },
  ],
] satisfies EditorToolbarItem<typeof customHandlers>[][]

const mentionMenuItems = computed(() => mentionItems(catalog.value, fields.value))

// The menu renders inside the editor's DOM; appending it to <body> keeps it
// out of the editor card's clipping box and anchored to the cursor viewport.
function appendToBody(): HTMLElement {
  return document.body
}

function onImageFile(event: Event): void {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (!file.type.startsWith('image/')) {
    toast.add({ title: 'Choose an image file', color: 'error' })
    return
  }
  if (file.size > 1024 * 1024) {
    toast.add({ title: 'The image must be 1 MB or smaller', color: 'error' })
    return
  }
  const reader = new FileReader()
  reader.onload = () => {
    const src = typeof reader.result === 'string' ? reader.result : ''
    const editor = pendingImageEditor
    pendingImageEditor = null
    if (src && editor && !editor.isDestroyed) {
      editor.chain().focus().setImage({ src }).run()
    }
  }
  reader.readAsDataURL(file)
}

const usedKeys = computed(() => usedFieldKeys(serializedBody.value))

function insertCatalogField(field: CatalogField): void {
  const editor = editorRef.value?.editor
  if (!editor || editor.isDestroyed) return
  insertField(editor, { id: field.key, label: field.label }, field.kind === 'block' ? 'block' : 'field')
}

// ------------------------------------------------------------------- preview
const previewOpen = ref(true)

onBeforeUnmount(() => {
  pendingImageEditor = null
})
</script>

<template>
  <UDashboardPanel id="template">
    <template #header>
      <PageHeader>
        <template #title>
          <UBreadcrumb :items="breadcrumb" />
        </template>
      </PageHeader>
    </template>

    <template #body>
      <USkeleton v-if="templatePending && !template && !templateError" class="h-64 w-full" />

      <UAlert
        v-else-if="templateError && !notFound && !template"
        color="error"
        icon="i-lucide-circle-alert"
        title="Cannot load the template"
        :description="templateError.ui.message"
      >
        <template #actions>
          <UButton
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-refresh-cw"
            label="Retry"
            @click="retry"
          />
        </template>
      </UAlert>

      <UEmpty
        v-else-if="notFound && !template"
        icon="i-lucide-file-text"
        title="Template not found"
        description="This template does not exist or was deleted."
        :actions="[{ label: 'Back to templates', to: '/templates', color: 'neutral', variant: 'outline' }]"
      />

      <template v-else-if="template">
        <div class="flex flex-col gap-4">
          <!-- 1. Title bar: what this template is called, whether it is the default, and Save. -->
          <UCard :ui="{ body: 'p-4 sm:p-4' }">
            <div class="flex flex-wrap items-start gap-x-6 gap-y-3">
              <UFormField
                label="Template name"
                :error="shownErrors.name"
                class="min-w-64 flex-1"
              >
                <UInput
                  v-model="name"
                  placeholder="Template name"
                  maxlength="200"
                  class="w-full"
                  :color="shownErrors.name ? 'error' : undefined"
                  @keydown.enter.prevent
                />
              </UFormField>

              <UFormField
                label="Default template"
                :description="defaultLocked ? 'Make another template the default to change this' : 'Used by every client without a template of its own'"
              >
                <USwitch v-model="isDefault" :disabled="defaultLocked" aria-label="Default template" />
              </UFormField>

              <div class="flex items-center gap-3 self-end">
                <UBadge v-if="dirty" color="warning" variant="subtle" label="Unsaved changes" />
                <UButton
                  color="primary"
                  icon="i-lucide-save"
                  label="Save"
                  :loading="saving"
                  :disabled="!canSave"
                  @click="save"
                />
              </div>
            </div>
          </UCard>

          <!-- 2. The editor on the left, the fields you can use on the right. -->
          <div class="grid items-start gap-4 md:grid-cols-[1fr_320px]">
            <div class="flex min-w-0 flex-col gap-4">
              <UAlert
                v-if="shownErrors.body_html"
                color="error"
                icon="i-lucide-circle-alert"
                :description="shownErrors.body_html"
              />

              <UCard :ui="{ root: 'overflow-visible', body: 'p-0' }">
                <UEditor
                  ref="editorRef"
                  v-model="bodyHtml"
                  content-type="html"
                  :mention="false"
                  :image="TEMPLATE_IMAGE_OPTIONS"
                  :extensions="extensions"
                  :handlers="customHandlers"
                  placeholder="Write the invoice template. Type { for a field."
                  class="w-full"
                >
                  <template #default="{ editor }">
                    <UEditorToolbar
                      :editor="editor"
                      :items="toolbarItems"
                      class="border-b border-muted px-3 py-1.5 overflow-x-auto"
                    />
                    <UEditorMentionMenu
                      :editor="editor"
                      char="{"
                      :items="mentionMenuItems"
                      :append-to="appendToBody"
                    />
                    <UEditorDragHandle :editor="editor" />
                  </template>
                </UEditor>
              </UCard>
            </div>

            <div class="flex min-w-0 flex-col gap-4">
              <UAlert
                v-if="shownErrors.fields"
                color="error"
                icon="i-lucide-circle-alert"
                :description="shownErrors.fields"
              />

              <FieldsPanel v-model:fields="fields" :used-keys="usedKeys" />
              <CatalogPanel :catalog="catalog" :loading="catalogPending" @insert="insertCatalogField" />
            </div>
          </div>

          <!-- 3. The live preview, under everything else; open until you fold it. -->
          <TemplatePreview v-model:open="previewOpen" :body="serializedBody" :fields="fields" />
        </div>

 type="file" accept="image/*" class="hidden" @change="onImageFile">
      </template>
    </template>
  </UDashboardPanel>
</template>

<style scoped>
:deep(.template-field) {
  display: inline-block;
  padding: 0 0.4rem;
  border: 1px solid var(--ui-border);
  border-radius: 0.25rem;
  background: var(--ui-bg-elevated);
  color: var(--ui-text-muted);
  font-size: 0.875em;
  line-height: 1.5;
}

:deep(div[data-block="charges"]) {
  padding: 0.75rem;
  border: 1px dashed var(--ui-border);
  border-radius: 0.25rem;
  color: var(--ui-text-muted);
  font-size: 0.875rem;
}

:deep(div[data-block="charges"])::before {
  content: "Charges table (repeats per line)";
}
</style>
