import { describe, expect, it } from 'vitest'
import { formatCompact, formatCount, formatDate } from './format'

describe('formatCount', () => {
  it('uses en-US thousands separators', () => {
    expect(formatCount(1_234_567)).toBe('1,234,567')
  })
})

describe('formatCompact', () => {
  it.each([
    [999, '999'],
    [12.34, '12.34'],
    [1234, '1.2K'],
    [5_400_000, '5.4M'],
    [2.1e9, '2.1B'],
  ])('formats %d as %s', (value, expected) => {
    expect(formatCompact(value)).toBe(expected)
  })
})

describe('formatDate', () => {
  it('formats the calendar date with its weekday', () => {
    expect(formatDate('2025-12-11')).toBe('Thu 11 Dec 2025')
    expect(formatDate('2026-12-11')).toBe('Fri 11 Dec 2026')
  })

  it('accepts custom formatting options', () => {
    expect(formatDate('2026-12-11', { month: 'long', year: 'numeric' })).toBe('December 2026')
  })
})
