import type { Day } from '../bindings/openrouting/internal/usage/models'
import { formatCompact, formatCount, formatDate } from './format'

export type Metric = 'all' | 'nocache'

export function dayValue(d: Day, m: Metric): number {
  return m === 'nocache' ? d.Total - d.CacheRead : d.Total
}

function utcDate(iso: string): Date {
  const [year, month, day] = iso.split('-').map(Number)
  const date = new Date(Date.UTC(2000, 0, 1))
  date.setUTCFullYear(year, month - 1, day)
  return date
}

export function buildWeeks(from: string, to: string): (string | null)[][] {
  if (from > to) return []
  const date = utcDate(from)
  const end = utcDate(to)
  date.setUTCDate(date.getUTCDate() - date.getUTCDay())

  const weeks: (string | null)[][] = []
  while (date <= end) {
    const week = Array.from({ length: 7 }, () => {
      const iso = date.toISOString().split('T')[0]
      date.setUTCDate(date.getUTCDate() + 1)
      return iso >= from && iso <= to ? iso : null
    })
    weeks.push(week)
  }
  return weeks
}

export function thresholds(values: number[]): [number, number, number] {
  const sorted = values.filter(v => v > 0).sort((a, b) => a - b)
  if (sorted.length === 0) return [0, 0, 0]
  const rank = (p: number) => sorted[Math.ceil(p * sorted.length) - 1]
  return [rank(0.25), rank(0.5), rank(0.75)]
}

export function levelOf(v: number, t: [number, number, number]): 0 | 1 | 2 | 3 | 4 {
  if (v <= 0) return 0
  if (v <= t[0]) return 1
  if (v <= t[1]) return 2
  if (v <= t[2]) return 3
  return 4
}

export function monthLabels(weeks: (string | null)[][]): { col: number; label: string }[] {
  const labels: { col: number; label: string }[] = []
  weeks.forEach((week, col) => {
    const date = col === 0 ? week.find(Boolean) : week.find(d => d?.endsWith('-01'))
    if (date && (labels.length === 0 || col - labels[labels.length - 1].col >= 3)) {
      labels.push({ col, label: formatDate(date, { month: 'short' }) })
    }
  })
  return labels
}

export function tooltipLines(d: Day, m: Metric): string[] {
  const value = dayValue(d, m)
  const separator = ' \u00b7 '
  const tokens = value > 0 ? `${formatCount(value)} tokens` : 'No tokens'
  const lines = [`${tokens}${separator}${formatDate(d.Date)}`]
  if (value > 0) {
    const parts = [`input ${formatCompact(d.Input)}`]
    if (m === 'all') parts.push(`cache read ${formatCompact(d.CacheRead)}`)
    parts.push(`cache write ${formatCompact(d.CacheWrite)}`, `output ${formatCompact(d.Output)}`)
    lines.push(parts.join(separator))
  }
  const accounts = Object.entries(d.ByAccount ?? {})
    .filter((entry): entry is [string, number] => typeof entry[1] === 'number')
    .sort((a, b) => b[1] - a[1])
    .slice(0, 3)
  if (accounts.length) {
    lines.push(accounts.map(([name, count]) => `${name} ${formatCompact(count)}`).join(separator))
  }
  if (d.OpenrouteRuns > 0) {
    lines.push(`${formatCount(d.OpenrouteRuns)} openroute ${d.OpenrouteRuns === 1 ? 'run' : 'runs'}`)
  }
  return lines
}
