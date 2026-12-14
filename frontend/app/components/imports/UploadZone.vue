<script setup lang="ts">
import { uploadRejection, type UploadState } from '~/composables/useUpload'

/**
 * The dropzone and the live upload rows (wireframe *Imports · list +
 * upload*): one `UFileUpload` that starts a resumable tus upload per
 * picked file, and one row per upload with its progress and pause /
 * resume / cancel. A refused file (`.xls`, anything else unsupported)
 * never starts a request: it appears as an error row with the backend's
 * own hint. A duplicate lands as a warning with the link to the import
 * that already exists.
 *
 * `accepted` fires as soon as a supported workbook is picked, so the
 * modal that hosts the zone can close while the upload continues.
 */
const emit = defineEmits<{
  accepted: [file: File]
}>()

const { uploads, start, pause, resume, cancel } = useUpload()

/** Cleared right after every pick: the rows below are the state, not the input. */
const picked = ref<File | undefined>(undefined)

function onPick(value: unknown): void {
  picked.value = undefined
  const file = Array.isArray(value) ? value[0] : value
  if (file instanceof File) {
    start(file)
    if (uploadRejection(file) === null) emit('accepted', file)
  }
}

/** Files the zone's `accept` already refused: same error rows, still with the specific message. */
function onReject(files: File[]): void {
  for (const file of files) start(file)
}

/** The integer percentage of one row (byte counts, so a plain floor is fine). */
function pct(u: UploadState): number {
  return u.bytesTotal > 0 ? Math.floor((u.bytesSent * 100) / u.bytesTotal) : 0
}
</script>

<template>
  <div class="w-full">
    <UFileUpload
      :model-value="picked"
      icon="i-lucide-file-up"
      label="Drop a workbook or click to choose"
      description="Resumable upload · .xlsx, .xlsm or .csv"
      accept=".xlsx,.xlsm,.csv"
      reset
      class="min-h-28"
      @update:model-value="onPick"
      @reject="onReject"
    />

    <ul v-if="uploads.length" class="mt-2 flex flex-col gap-2">
      <li v-for="u in uploads" :key="u.key">
        <UAlert
          v-if="u.state === 'error'"
          color="error"
          icon="i-lucide-circle-alert"
          :title="u.error"
        >
          <template #actions>
            <UButton color="neutral" variant="outline" size="xs" label="Dismiss" @click="cancel(u.key)" />
          </template>
        </UAlert>

        <UAlert
          v-else-if="u.duplicateOf"
          color="warning"
          icon="i-lucide-file-warning"
          title="Already imported"
          description="This exact file was imported before, so the new upload was cancelled."
        >
          <template #actions>
            <UButton color="neutral" variant="outline" size="xs" label="Open it" :to="`/imports/${u.duplicateOf}`" />
          </template>
        </UAlert>

        <div v-else class="flex items-center gap-3 rounded-lg border border-default p-2.5">
          <UIcon :name="u.state === 'done' ? 'i-lucide-circle-check' : 'i-lucide-file-spreadsheet'" class="size-5 shrink-0" :class="u.state === 'done' ? 'text-success' : 'text-muted'" />
          <span class="min-w-0 flex-1 truncate">{{ u.fileName }}</span>
          <UProgress v-if="u.state !== 'done'" :model-value="pct(u)" size="xs" class="w-32 shrink-0" />
          <span v-if="u.state !== 'done'" class="w-9 shrink-0 text-xs text-muted tabular-nums text-end">{{ pct(u) }}%</span>
          <UButton
            v-if="u.state === 'uploading'"
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-pause"
            label="Pause"
            @click="pause(u.key)"
          />
          <UButton
            v-else-if="u.state === 'paused'"
            color="neutral"
            variant="outline"
            size="xs"
            icon="i-lucide-play"
            label="Resume"
            @click="resume(u.key)"
          />
          <UButton
            v-else-if="u.state === 'done' && u.importId"
            color="neutral"
            variant="link"
            size="xs"
            icon="i-lucide-folder-open"
            label="Open"
            :to="`/imports/${u.importId}`"
          />
          <UButton
            v-if="u.state !== 'done' || !u.importId"
            color="neutral"
            variant="ghost"
            size="xs"
            icon="i-lucide-x"
            :aria-label="`Remove ${u.fileName} from the list`"
            @click="cancel(u.key)"
          />
        </div>
      </li>
    </ul>
  </div>
</template>
