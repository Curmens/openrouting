import { describe, expect, it } from 'vitest'
import type { Day } from '../bindings/openrouting/internal/usage/models'
import { accountColor, rangeFor, totalsBy, yearChoices } from './usage'

const emptyDay: Day = {
  Date: '2026-12-11', Input: 0, CacheWrite: 0, CacheRead: 0, Output: 0, Total: 0,
  Messages: 0, Sessions: 0, ByAccount: null, ByModel: null, ByProject: null,
  OpenrouteRuns: 0, OpenrouteTokens: 0,
}

describe('usage ranges', () => {
  const today = '2026-12-11'

  it('offers the rolling range and the current and previous calendar years', () => {
    expect(yearChoices(today)).toEqual(['12m', '2026', '2025'])
    expect(rangeFor('12m', today)).toEqual({ From: '', To: '' })
    expect(rangeFor('2026', today)).toEqual({ From: '2026-01-01', To: today })
    expect(rangeFor('2025', today)).toEqual({ From: '2025-01-01', To: '2025-12-31' })
  })
})

describe('totalsBy', () => {
  it('sums days, breaks ties by name, drops zeroes, and groups overflow', () => {
    const days = [
      { ...emptyDay, ByAccount: { zeta: 5, beta: 4, alpha: 2, idle: 0 } },
      { ...emptyDay, ByAccount: { alpha: 2, gamma: 1 } },
      emptyDay,
    ]
    expect(totalsBy(days, 'ByAccount', 2)).toEqual([
      { name: 'zeta', value: 5 }, { name: 'alpha', value: 4 }, { name: 'Other', value: 5 },
    ])
    expect(totalsBy(days, 'ByModel')).toEqual([])
  })

  it('keeps eight entries by default before grouping the rest', () => {
    const ByProject = Object.fromEntries(Array.from({ length: 10 }, (_, i) => [`project${i}`, 10 - i]))
    const items = totalsBy([{ ...emptyDay, ByProject }], 'ByProject')
    expect(items).toHaveLength(9)
    expect(items[8]).toEqual({ name: 'Other', value: 3 })
  })
})

describe('accountColor', () => {
  it('colors by account order and wraps the palette after eight accounts', () => {
    const accounts = Array.from({ length: 9 }, (_, i) => ({ Name: `account${i}` }))
    expect(accountColor('account0', accounts)).toBe('var(--series-1)')
    expect(accountColor('account7', accounts)).toBe('var(--series-8)')
    expect(accountColor('account8', accounts)).toBe('var(--series-1)')
  })
})
