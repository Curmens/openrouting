import type { RouteKind, RouteStep, StepEdit } from '../bindings/openrouting/desktop/models'

// StepRow is one step in the route editor. from is the step's index in the
// layer's route when editing started, or -1 for a new step; the service keeps
// that step's agent and env settings.
export type StepRow = { key: number; from: number; backend: string; model: string; agent: string; env: boolean }

let nextKey = 1

export function rowsFrom(steps: RouteStep[] | null): StepRow[] {
  return (steps ?? []).map((step, index) => ({
    key: nextKey++, from: index, backend: step.Backend, model: step.Model, agent: step.Agent, env: step.Env,
  }))
}

export function newRow(backend: string): StepRow {
  return { key: nextKey++, from: -1, backend, model: '', agent: '', env: false }
}

export function moveRow(rows: StepRow[], index: number, delta: number): StepRow[] {
  const to = index + delta
  if (index < 0 || index >= rows.length || to < 0 || to >= rows.length) return rows
  const out = [...rows]
  const [row] = out.splice(index, 1)
  out.splice(to, 0, row)
  return out
}

export function toEdits(rows: StepRow[]): StepEdit[] {
  return rows.map((row) => ({ From: row.from, Backend: row.backend.trim(), Model: row.model.trim() }))
}

// changed reports whether the rows differ from the steps they started from.
export function changed(rows: StepRow[], steps: RouteStep[] | null): boolean {
  const base = steps ?? []
  if (rows.length !== base.length) return true
  return rows.some((row, index) => row.from !== index || row.backend.trim() !== base[index].Backend || row.model.trim() !== base[index].Model)
}

export function editProblem(rows: StepRow[]): string {
  if (rows.length === 0) return 'A route needs at least one step.'
  const missing = rows.findIndex((row) => !row.backend.trim())
  return missing >= 0 ? `Step ${missing + 1} needs a backend.` : ''
}

export function sourceText(source: string): string {
  if (source === 'project') return 'set in the project config'
  if (source === 'global') return 'set in the global config'
  return 'built-in default'
}

export function stepText(step: Pick<RouteStep, 'Text' | 'Agent' | 'Env'>): string {
  return step.Text + (step.Agent ? ` [agent ${step.Agent}]` : '') + (step.Env ? ' [env]' : '')
}

// layerSets reports whether the layer being edited sets its own route for kind.
export function layerSets(kind: RouteKind, project: boolean): boolean {
  return project ? kind.ProjectSets : kind.GlobalSets
}
