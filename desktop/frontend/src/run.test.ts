import { describe, expect, it, vi } from 'vitest'
import type { RunDone } from '../bindings/openrouting/desktop'
import { formatElapsed, lineTone, loadDraft, resultText, saveDraft, sizeTone } from './run'

describe('lineTone', () => {
  it.each([
    ['STATUS: DONE', false, 'status-good'],
    ['STATUS: BLOCKED', false, 'status-warn'],
    ['a note about STATUS: DONE', false, 'plain'],
    ['warning: output from the prompt', false, 'plain'],
    ['openroute: claude -> codex', true, 'route'],
    ['openroute: falling back', true, 'warn'],
    ['warning: large brief', true, 'warn'],
    ['claude finished: STATUS DONE', true, 'good'],
    ['claude finished: STATUS BLOCKED', true, 'warn'],
    ['other diagnostics', true, 'dim'],
  ] as const)('classifies %s (stderr=%s) as %s', (text, stderr, tone) => {
    expect(lineTone(text, stderr)).toBe(tone)
  })
})

it.each([[4.5, '5s'], [59.6, '1m 0s'], [65, '1m 5s'], [3725, '1h 2m']])(
  'formats %s seconds as %s', (seconds, expected) => {
    expect(formatElapsed(seconds)).toBe(expected)
  },
)

it('formats results with or without a status and prefers errors', () => {
  const done: RunDone = {
    ID: 1, Code: 0, Meaning: 'done', Status: 'DONE', Error: '', Seconds: 4.5, Cancelled: false, Preview: false,
  }
  expect(resultText(done)).toBe('exit 0, done, STATUS DONE (5s)')
  expect(resultText({ ...done, Status: '' })).toBe('exit 0, done (5s)')
  expect(resultText({ ...done, Error: 'could not run' })).toBe('failed: could not run')
})

it.each([[6000, 'ok'], [6001, 'warn'], [10000, 'warn'], [10001, 'bad']])(
  'colors %s bytes as %s', (Bytes, expected) => {
    expect(sizeTone({ Bytes, Warn: 6000, Max: 10000 })).toBe(expected)
  },
)

it('persists independent drafts and falls back to empty fields for invalid storage', () => {
  const values = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => values.set(key, value),
  })
  try {
    const empty = { Task: '', Context: '', DoneWhen: '', Budget: '', Evidence: '' }
    expect(loadDraft('a')).toEqual(empty)
    const draft = { ...empty, Task: 'Summarize changes', Context: 'First line\nSecond line' }
    saveDraft('a', draft)
    expect(values.get('openroute.draft.a')).toBe(JSON.stringify(draft))
    expect(loadDraft('a')).toEqual(draft)
    expect(loadDraft('b')).toEqual(empty)
    values.set('openroute.draft.b', '{')
    expect(loadDraft('b')).toEqual(empty)
  } finally {
    vi.unstubAllGlobals()
  }
})
