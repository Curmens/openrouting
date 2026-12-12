const count = new Intl.NumberFormat('en-US')
const compact = new Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 1 })

export function formatCount(n: number): string {
  return count.format(n)
}

export function formatCompact(n: number): string {
  return Math.abs(n) < 1000 ? String(n) : compact.format(n)
}

export function formatDate(iso: string, opts?: Intl.DateTimeFormatOptions): string {
  const [year, month, day] = iso.split('-').map(Number)
  const date = new Date(0)
  date.setUTCFullYear(year, month - 1, day)
  const options = opts ?? { weekday: 'short', day: 'numeric', month: 'short', year: 'numeric' }
  const formatted = new Intl.DateTimeFormat('en-GB', { ...options, timeZone: 'UTC' }).format(date)
  return opts ? formatted : formatted.replace(',', '')
}

// errorText is a failed binding call's message without the RuntimeError
// prefix the Wails runtime adds.
export function errorText(cause: unknown): string {
  const text = cause instanceof Error ? cause.message : String(cause)
  return text.replace(/^(Runtime)?Error:\s*/, '')
}
