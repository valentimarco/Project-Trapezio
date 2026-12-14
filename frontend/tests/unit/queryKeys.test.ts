import { describe, expect, it } from 'vitest'
import { qk } from '../../app/utils/queryKeys'

describe('invoice query keys', () => {
  it('exposes list, home and total keys under the invoices prefix', () => {
    expect(qk.invoices.all).toEqual(['invoices'])
    expect(qk.invoices.list).toEqual(['invoices', 'list'])
    expect(qk.invoices.home).toEqual(['invoices', 'home'])
    expect(qk.invoices.total).toEqual(['invoices', 'total'])
    expect(qk.invoices.list.slice(0, qk.invoices.all.length)).toEqual(qk.invoices.all)
    expect(qk.invoices.home.slice(0, qk.invoices.all.length)).toEqual(qk.invoices.all)
    expect(qk.invoices.total.slice(0, qk.invoices.all.length)).toEqual(qk.invoices.all)
  })
})
