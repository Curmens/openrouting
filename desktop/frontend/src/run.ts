import type { BriefFields, RunDone } from '../bindings/openrouting/desktop'

export type Tone = 'route' | 'warn' | 'good' | 'status-good' | 'status-warn' | 'dim' | 'plain'

export function lineTone(text: string, stderr: boolean): Tone {
  if (!stderr) {
    const line = text.trim()
    if (line === 'STATUS: DONE') return 'status-good'
    return /^STATUS:\s*\S/.test(line) ? 'status-warn' : 'plain'
  }
  if (text.startsWith('openroute: ') && text.includes(' -> ')) return 'route'
  if (text.startsWith('openroute: ') || text.startsWith('warning: ')) return 'warn'
  if (/ finished: STATUS DONE\b/.test(text)) return 'good'
  if (text.includes(' finished: STATUS ')) return 'warn'
  return 'dim'
}

export function formatElapsed(seconds: number): string {
  const total = Math.round(seconds)
  if (total < 60) return `${total}s`
  if (total < 3600) return `${Math.floor(total / 60)}m ${total % 60}s`
  return `${Math.floor(total / 3600)}h ${Math.floor(total / 60) % 60}m`
}

export function resultText(d: RunDone): string {
  if (d.Error) return `failed: ${d.Error}`
  const parts = [`exit ${d.Code}`, d.Meaning, d.Status && `STATUS ${d.Status}`]
  return `${parts.filter(Boolean).join(', ')} (${formatElapsed(d.Seconds)})`
}

export function sizeTone(c: { Bytes: number; Warn: number; Max: number }): 'ok' | 'warn' | 'bad' {
  return c.Bytes > c.Max ? 'bad' : c.Bytes > c.Warn ? 'warn' : 'ok'
}

export function loadDraft(projectID: string): BriefFields {
  const fields: BriefFields = { Task: '', Context: '', DoneWhen: '', Budget: '', Evidence: '' }
  try {
    const saved = JSON.parse(localStorage.getItem(`openroute.draft.${projectID}`) ?? 'null')
    for (const field of Object.keys(fields) as (keyof BriefFields)[]) {
      if (typeof saved?.[field] === 'string') fields[field] = saved[field]
    }
  } catch {
    // Ignore an unreadable draft so the composer can still open.
  }
  return fields
}

export function saveDraft(projectID: string, fields: BriefFields) {
  localStorage.setItem(`openroute.draft.${projectID}`, JSON.stringify(fields))
}
