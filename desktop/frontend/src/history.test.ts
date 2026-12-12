import { describe, expect, it } from 'vitest'
import { groupTotals, runTotals, shortTime, statusTone } from './history'
import type { RunInfo } from './history'

const base: RunInfo = {
  ProjectID: 'project', ProjectName: 'Project', Time: '2026-12-11T10:20:09',
  Kind: 'code', Backend: 'codex', Model: '', Outcome: '', Status: 'DONE',
  Exit: 0, Seconds: 1.5, TokenTotal: 100, TokenText: '', Fallbacks: null,
}

const runs: RunInfo[] = [
  base,
  { ...base, Backend: 'claude', Kind: 'review', Seconds: 2, TokenTotal: 200, Fallbacks: ['codex:unavailable', 'gemini:unavailable'] },
  { ...base, Backend: 'claude', Status: 'BLOCKED', Exit: 3, Seconds: 3, TokenTotal: 300, Fallbacks: [] },
  { ...base, Status: '', Exit: 130, Seconds: 4, TokenTotal: 400, Fallbacks: ['claude:unavailable'] },
]

it('totals runs and counts runs with fallbacks, not fallback entries', () => {
  expect(runTotals(runs)).toEqual({ runs: 4, done: 2, fallbacks: 2, seconds: 10.5, tokens: 1000 })
})

it('groups runs by backend and kind, in that order', () => {
  expect(groupTotals(runs)).toEqual([
    { backend: 'claude', kind: 'code', runs: 1, done: 0, seconds: 3, tokens: 300 },
    { backend: 'claude', kind: 'review', runs: 1, done: 1, seconds: 2, tokens: 200 },
    { backend: 'codex', kind: 'code', runs: 2, done: 1, seconds: 5.5, tokens: 500 },
  ])
})

describe('shortTime', () => {
  it.each([
    ['2026-12-11T10:20:09', '10:20'],
    ['2026-12-10T10:20:09', '10 Dec 10:20'],
    ['2025-12-11T10:20:09', '11 Dec 2025'],
  ])('formats %s as %s', (time, expected) => {
    expect(shortTime(time, '2026-12-11')).toBe(expected)
  })
})

describe('statusTone', () => {
  it.each([
    ['DONE', 0, 'good'],
    ['', 130, 'warn'],
    ['BLOCKED', 3, 'warn'],
    ['', 3, 'bad'],
  ])('classifies status %j and exit %d as %s', (Status, Exit, expected) => {
    expect(statusTone({ Status, Exit })).toBe(expected)
  })
})
