import { formatCount } from './format'
import type { AccountStatus, AddRequest, TestResult } from '../bindings/openrouting/desktop/models'

// tildePath shortens a path under a home folder to ~/…
export function tildePath(path: string): string {
  return path.replace(/^(\/Users|\/home)\/[^/]+(?=\/|$)/, '~').replace(/^[A-Za-z]:\\Users\\[^\\]+(?=\\|$)/, '~')
}

export function statusText(status: AccountStatus | undefined): string {
  if (!status) return 'checking…'
  return status.Detail ? `${status.State} (${status.Detail})` : status.State
}

export function testResultText(name: string, result: TestResult): string {
  if (result.Outcome !== 'done') {
    return `${name}: ${result.Outcome}${result.Reason ? `: ${result.Reason}` : ''}`
  }
  const tokens = result.Tokens > 0 ? ` · ${formatCount(result.Tokens)} tokens` : ''
  return `${name}: ${result.Status || 'done'} in ${result.Seconds.toFixed(1)}s${tokens}`
}

export type AddForm = {
  cli: string
  name: string
  dir: string
  description: string
  model: string
  kinds: string[]
  project: boolean
}

export function emptyAddForm(cli = ''): AddForm {
  return { cli, name: '', dir: '', description: '', model: '', kinds: [], project: false }
}

export function addRequest(form: AddForm): AddRequest {
  return {
    CLI: form.cli,
    Name: form.name.trim(),
    Dir: form.dir.trim(),
    Description: form.description.trim(),
    Model: form.model.trim(),
    Kinds: [...form.kinds],
    Project: form.project,
  }
}

// lineLinks splits an output line into text and http(s) links, so links can
// be shown as buttons that open the browser.
export function lineLinks(text: string): { text: string; url?: string }[] {
  const parts: { text: string; url?: string }[] = []
  const re = /https?:\/\/[^\s"'<>]+/g
  let last = 0
  for (const match of text.matchAll(re)) {
    const url = match[0].replace(/[.,;:)\]]+$/, '')
    const start = match.index ?? 0
    if (start > last) parts.push({ text: text.slice(last, start) })
    parts.push({ text: url, url })
    last = start + url.length
  }
  if (last < text.length) parts.push({ text: text.slice(last) })
  return parts
}
