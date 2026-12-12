import type { HistoryService } from '../bindings/openrouting/desktop'
import { formatDate } from './format'

export type RunInfo = NonNullable<Awaited<ReturnType<typeof HistoryService.Runs>>>[number]

export function runTotals(runs: readonly RunInfo[]) {
  const totals = { runs: runs.length, done: 0, fallbacks: 0, seconds: 0, tokens: 0 }
  for (const run of runs) {
    if (run.Status === 'DONE') totals.done++
    if (run.Fallbacks?.length) totals.fallbacks++
    totals.seconds += run.Seconds
    totals.tokens += run.TokenTotal
  }
  return totals
}

export function groupTotals(runs: readonly RunInfo[]) {
  const groups = new Map<string, RunInfo[]>()
  for (const run of runs) {
    const key = JSON.stringify([run.Backend, run.Kind])
    const group = groups.get(key)
    if (group) group.push(run)
    else groups.set(key, [run])
  }
  return [...groups.values()].map(group => {
    const { Backend: backend, Kind: kind } = group[0]
    const { runs, done, seconds, tokens } = runTotals(group)
    return { backend, kind, runs, done, seconds, tokens }
  }).sort((a, b) => {
    const left = a.backend === b.backend ? a.kind : a.backend
    const right = a.backend === b.backend ? b.kind : b.backend
    return left < right ? -1 : left > right ? 1 : 0
  })
}

export function shortTime(t: string, today: string): string {
  const date = t.slice(0, 10)
  const time = t.slice(11, 16)
  if (date === today) return time
  const sameYear = date.slice(0, 4) === today.slice(0, 4)
  const label = formatDate(date, { day: 'numeric', month: 'short', year: sameYear ? undefined : 'numeric' })
  return sameYear ? `${label} ${time}` : label
}

export function statusTone(run: Pick<RunInfo, 'Status' | 'Exit'>): 'good' | 'warn' | 'bad' {
  if (run.Status === 'DONE') return 'good'
  if (run.Exit === 124 || run.Exit === 130 || run.Status === 'BLOCKED' || run.Status === 'BUDGET_EXHAUSTED') return 'warn'
  return 'bad'
}
