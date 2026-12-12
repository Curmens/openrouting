import { describe, expect, it } from 'vitest'
import { changed, editProblem, layerSets, moveRow, newRow, rowsFrom, sourceText, stepText, toEdits } from './routes'
import type { RouteKind, RouteStep } from '../bindings/openrouting/desktop/models'

const step = (Backend: string, Model = '', Agent = '', Env = false): RouteStep => ({
  Backend, Model, Agent, Env, Text: Model ? `${Backend}:${Model}` : Backend,
})
const steps = [step('claude', 'opus', 'reviewer'), step('claude-2', 'opus'), step('codex-2')]

describe('rowsFrom and toEdits', () => {
  it('keeps each step index so the service can keep agent and env', () => {
    const rows = rowsFrom(steps)
    expect(rows.map((row) => row.from)).toEqual([0, 1, 2])
    expect(rows[0].agent).toBe('reviewer')
    expect(toEdits(rows)).toEqual([
      { From: 0, Backend: 'claude', Model: 'opus' }, { From: 1, Backend: 'claude-2', Model: 'opus' }, { From: 2, Backend: 'codex-2', Model: '' },
    ])
  })
  it('marks new steps with -1 and trims fields', () => {
    const row = { ...newRow(' codex '), model: ' gpt ' }
    expect(toEdits([row])).toEqual([{ From: -1, Backend: 'codex', Model: 'gpt' }])
  })
  it('accepts a null route', () => expect(rowsFrom(null)).toEqual([]))
})

describe('moveRow', () => {
  it('moves a step up and down', () => {
    const rows = rowsFrom(steps)
    expect(moveRow(rows, 2, -1).map((row) => row.backend)).toEqual(['claude', 'codex-2', 'claude-2'])
    expect(moveRow(rows, 0, 1).map((row) => row.backend)).toEqual(['claude-2', 'claude', 'codex-2'])
  })
  it('ignores moves past either end', () => {
    const rows = rowsFrom(steps)
    expect(moveRow(rows, 0, -1)).toBe(rows)
    expect(moveRow(rows, 2, 1)).toBe(rows)
  })
})

describe('changed', () => {
  it('is false for an untouched route', () => expect(changed(rowsFrom(steps), steps)).toBe(false))
  it('sees a move, a model change, a removal and an addition', () => {
    const rows = rowsFrom(steps)
    expect(changed(moveRow(rows, 0, 1), steps)).toBe(true)
    expect(changed([{ ...rows[0], model: 'sonnet' }, rows[1], rows[2]], steps)).toBe(true)
    expect(changed(rows.slice(1), steps)).toBe(true)
    expect(changed([...rows, newRow('codex')], steps)).toBe(true)
  })
})

describe('editProblem', () => {
  it('refuses an empty route', () => expect(editProblem([])).toBe('A route needs at least one step.'))
  it('names a step without a backend', () => {
    expect(editProblem([...rowsFrom(steps), newRow('  ')])).toBe('Step 4 needs a backend.')
  })
  it('accepts a full route', () => expect(editProblem(rowsFrom(steps))).toBe(''))
})

describe('labels', () => {
  it('names where a route comes from', () => {
    expect(sourceText('project')).toBe('set in the project config')
    expect(sourceText('global')).toBe('set in the global config')
    expect(sourceText('built-in')).toBe('built-in default')
  })
  it('shows agent and env on a step', () => {
    expect(stepText(step('claude', 'opus', 'reviewer', true))).toBe('claude:opus [agent reviewer] [env]')
    expect(stepText(step('codex-2'))).toBe('codex-2')
  })
  it('knows which layer sets the route', () => {
    const kind = { GlobalSets: true, ProjectSets: false } as RouteKind
    expect(layerSets(kind, false)).toBe(true)
    expect(layerSets(kind, true)).toBe(false)
  })
})
