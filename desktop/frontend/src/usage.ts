import type { Day } from '../bindings/openrouting/internal/usage/models'

export function rangeFor(choice: string, today: string): { From: string; To: string } {
  if (choice === '12m') return { From: '', To: '' }
  return { From: `${choice}-01-01`, To: choice === today.slice(0, 4) ? today : `${choice}-12-31` }
}

export function yearChoices(today: string): string[] {
  const year = today.slice(0, 4)
  return ['12m', year, String(Number(year) - 1)]
}

export function totalsBy(days: Day[], key: 'ByAccount' | 'ByModel' | 'ByProject', limit = 8): { name: string; value: number }[] {
  const sums = new Map<string, number>()
  for (const day of days) {
    for (const [name, value] of Object.entries(day[key] ?? {})) {
      sums.set(name, (sums.get(name) ?? 0) + (value ?? 0))
    }
  }
  const items = Array.from(sums, ([name, value]) => ({ name, value }))
    .filter(item => item.value !== 0)
    .sort((a, b) => b.value - a.value || a.name.localeCompare(b.name))
  const top = items.slice(0, limit)
  const other = items.slice(limit).reduce((sum, item) => sum + item.value, 0)
  if (other !== 0) top.push({ name: 'Other', value: other })
  return top
}

export function accountColor(name: string, accounts: { Name: string }[]): string {
  const index = accounts.findIndex(account => account.Name === name)
  return `var(--series-${(Math.max(0, index) % 8) + 1})`
}
