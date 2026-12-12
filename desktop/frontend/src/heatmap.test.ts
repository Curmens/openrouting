import { describe, expect, it } from 'vitest'
import type { Day } from '../bindings/openrouting/internal/usage/models'
import { buildWeeks, dayValue, levelOf, monthLabels, thresholds, tooltipLines } from './heatmap'

const emptyDay: Day = {
  Date: '2026-12-11', Input: 0, CacheWrite: 0, CacheRead: 0, Output: 0, Total: 0,
  Messages: 0, Sessions: 0, ByAccount: null, ByModel: null, ByProject: null,
  OpenrouteRuns: 0, OpenrouteTokens: 0,
}

describe('buildWeeks', () => {
  it('pads a year to whole Sunday-first weeks', () => {
    const weeks = buildWeeks('2026-01-01', '2026-12-31')
    expect(weeks).toHaveLength(53)
    expect(weeks[0]).toEqual([null, null, null, null, '2026-01-01', '2026-01-02', '2026-01-03'])
    expect(weeks[52]).toEqual([
      '2026-12-27', '2026-12-28', '2026-12-29', '2026-12-30', '2026-12-31', null, null,
    ])
  })

  it('includes leap day', () => {
    expect(buildWeeks('2028-02-28', '2028-03-01')).toEqual([
      [null, '2028-02-28', '2028-02-29', '2028-03-01', null, null, null],
    ])
  })
})

describe('heat levels', () => {
  it('uses nearest-rank quartiles of positive values and inclusive cutoffs', () => {
    const t = thresholds([0, 5, 1, 9, 3, 7, 100])
    expect(t).toEqual([3, 5, 9])
    expect([0, 1, 3, 5, 9, 100].map(v => levelOf(v, t))).toEqual([0, 1, 1, 2, 3, 4])
    expect(thresholds([-1, 0])).toEqual([0, 0, 0])
  })
})

describe('monthLabels', () => {
  it('labels all months for a full year, starting in the first column', () => {
    const labels = monthLabels(buildWeeks('2026-01-01', '2026-12-31'))
    expect(labels[0]).toEqual({ col: 0, label: 'Jan' })
    expect(labels).toHaveLength(12)
  })

  it('skips a month label less than three columns after the previous label', () => {
    expect(monthLabels(buildWeeks('2026-01-30', '2026-02-07'))).toEqual([{ col: 0, label: 'Jan' }])
  })
})

describe('tooltipLines', () => {
  it('only shows the date and no tokens for an empty day', () => {
    expect(tooltipLines(emptyDay, 'all')).toEqual(['No tokens \u00b7 Fri 11 Dec 2026'])
  })

  it('uses the selected metric and shows the top accounts and run count', () => {
    const busyDay: Day = {
      ...emptyDay, Input: 35000, CacheRead: 489657, Output: 5800, Total: 530457,
      ByAccount: { other: 500, 'codex-2': 7000, local: 1000, claude: 138000 }, OpenrouteRuns: 4,
    }
    expect(dayValue(busyDay, 'all')).toBe(530457)
    expect(dayValue(busyDay, 'nocache')).toBe(40800)
    expect(tooltipLines(busyDay, 'all')).toEqual([
      '530,457 tokens \u00b7 Fri 11 Dec 2026',
      'input 35K \u00b7 cache read 489.7K \u00b7 cache write 0 \u00b7 output 5.8K',
      'claude 138K \u00b7 codex-2 7K \u00b7 local 1K',
      '4 openroute runs',
    ])
    expect(tooltipLines({ ...busyDay, OpenrouteRuns: 1 }, 'nocache')).toEqual([
      '40,800 tokens \u00b7 Fri 11 Dec 2026',
      'input 35K \u00b7 cache write 0 \u00b7 output 5.8K',
      'claude 138K \u00b7 codex-2 7K \u00b7 local 1K',
      '1 openroute run',
    ])
  })
})
