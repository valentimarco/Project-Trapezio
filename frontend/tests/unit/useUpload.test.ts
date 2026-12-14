import { describe, expect, it } from 'vitest'
import { buildTusOptions, idempotencyKey, resolveImportId, uploadRejection } from '../../app/composables/useUpload'

/**
 * The pure tus helpers of the upload composable (Task 8): options shape,
 * idempotency key, import-id resolution and the client-side file gate.
 * The composable itself (`useUpload()`) is exercised by the browser check:
 * it needs a query cache and a router to be meaningful.
 */
describe('useUpload helpers', () => {
  it('tus options carry filename, idempotency key, tracing headers', () => {
    const f = new File(['x'], 'best.xlsx', { lastModified: 1 })
    const o = buildTusOptions(f, 'http://api', { 'X-PostHog-Distinct-Id': 'd' })
    expect(o.endpoint).toBe('http://api/uploads/'); expect(o.metadata).toEqual({ filename: 'best.xlsx' })
    expect(o.headers).toEqual({ 'Idempotency-Key': 'gyver-best.xlsx-1-1', 'X-PostHog-Distinct-Id': 'd' })
  })

  it('tus options carry chunk size, retry delays and resumability', () => {
    const o = buildTusOptions(new File(['x'], 'best.xlsx', { lastModified: 1 }), 'http://api', {})
    expect(o.chunkSize).toBe(8 * 1024 * 1024)
    expect(o.retryDelays).toEqual([0, 1000, 3000, 5000])
    expect(o.storeFingerprintForResuming).toBe(true)
  })

  it('the endpoint tolerates a trailing slash on the API base URL', () => {
    const o = buildTusOptions(new File(['x'], 'best.xlsx', { lastModified: 1 }), 'http://api/', {})
    expect(o.endpoint).toBe('http://api/uploads/')
  })

  it('idempotency key format', () => {
    expect(idempotencyKey(new File(['ab'], 'worst.xlsm', { lastModified: 1700000000000 })))
      .toBe('gyver-worst.xlsm-2-1700000000000')
    expect(idempotencyKey(new File([], 'typical.csv', { lastModified: 7 })))
      .toBe('gyver-typical.csv-0-7')
  })

  it('resolveImportId prefers header', async () => { expect(await resolveImportId('I1', 'http://api/uploads/U1', async () => 'I2')).toBe('I1') })

  it('resolveImportId falls back to upload_id', async () => {
    const seen: string[] = []
    expect(await resolveImportId(null, 'http://api/uploads/U1', async u => { seen.push(u); return 'I2' })).toBe('I2'); expect(seen).toEqual(['U1'])
  })

  it('resolveImportId reads the last path segment of the upload URL', async () => {
    const seen: string[] = []
    await resolveImportId(null, 'http://api/uploads/9f2c/', async u => { seen.push(u); return null })
    expect(seen).toEqual(['9f2c'])
  })

  it('resolveImportId returns null when neither header nor lookup yields an id', async () => {
    expect(await resolveImportId(null, 'http://api/uploads/U1', async () => null)).toBeNull()
    expect(await resolveImportId('', 'http://api/uploads/U1', async () => null)).toBeNull()
  })

  it('rejects legacy .xls client-side with the backend hint', () => {
    expect(uploadRejection(new File(['x'], 'old.xls'))).toContain('Save the file as .xlsx')
  })

  it('rejects files with other extensions without starting an upload', () => {
    expect(uploadRejection(new File(['x'], 'report.pdf'))).toContain('.xlsx')
    expect(uploadRejection(new File(['x'], 'noext'))).not.toBeNull()
    expect(uploadRejection(new File(['x'], 'archive.tar.gz'))).not.toBeNull()
  })

  it('accepts the three supported extensions, case-insensitively', () => {
    expect(uploadRejection(new File(['x'], 'best.xlsx'))).toBeNull()
    expect(uploadRejection(new File(['x'], 'BEST.XLSX'))).toBeNull()
    expect(uploadRejection(new File(['x'], 'typical.xlsm'))).toBeNull()
    expect(uploadRejection(new File(['x'], 'rows.CSV'))).toBeNull()
  })
})
