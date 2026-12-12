import { describe, expect, it } from 'vitest'
import { errorText, formatCompact, formatCount, formatDate } from './format'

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

describe('errorText', () => {
  it('drops the RuntimeError prefix from binding errors', () => {
    expect(errorText(new Error("RuntimeError: backend 'claude-2' already exists (project)"))).toBe("backend 'claude-2' already exists (project)")
    expect(errorText("RuntimeError: unknown kind 'nope'")).toBe("unknown kind 'nope'")
  })
  it('keeps other messages whole', () => {
    expect(errorText('kind needs at least one route step')).toBe('kind needs at least one route step')
    expect(errorText(new Error('Error: busy'))).toBe('busy')
  })
})
