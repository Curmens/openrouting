import { describe, expect, it } from 'vitest'
import { addRequest, emptyAddForm, lineLinks, statusText, testResultText, tildePath } from './accounts'
import type { TestResult } from '../bindings/openrouting/desktop/models'

const result = (over: Partial<TestResult>): TestResult => ({
  Backend: 'claude-2', Model: '', Outcome: 'done', Status: 'DONE', Reason: '', Seconds: 4.23, Tokens: 1234, Code: 0, ...over,
})

describe('tildePath', () => {
  it('shortens home folders', () => {
    expect(tildePath('/Users/pat/.openrouting/config.json')).toBe('~/.openrouting/config.json')
    expect(tildePath('/home/pat')).toBe('~')
    expect(tildePath('C:\\Users\\pat\\.openrouting')).toBe('~\\.openrouting')
  })
  it('leaves other paths alone', () => {
    expect(tildePath('/opt/openroute')).toBe('/opt/openroute')
    expect(tildePath('/Users')).toBe('/Users')
  })
})

describe('statusText', () => {
  it('says checking while loading', () => expect(statusText(undefined)).toBe('checking…'))
  it('adds the detail', () => {
    expect(statusText({ State: 'signed in', Detail: 'pro', SignedIn: true })).toBe('signed in (pro)')
    expect(statusText({ State: 'not installed', Detail: '', SignedIn: false })).toBe('not installed')
  })
})

describe('testResultText', () => {
  it('reports a finished test with tokens', () => {
    expect(testResultText('claude-2', result({}))).toBe('claude-2: DONE in 4.2s · 1,234 tokens')
  })
  it('leaves out zero tokens', () => {
    expect(testResultText('codex', result({ Tokens: 0 }))).toBe('codex: DONE in 4.2s')
  })
  it('reports an unavailable backend with its reason', () => {
    expect(testResultText('claude', result({ Outcome: 'unavailable', Reason: "looks like a usage/auth limit" })))
      .toBe('claude: unavailable: looks like a usage/auth limit')
  })
  it('reports a timeout without a reason', () => {
    expect(testResultText('claude', result({ Outcome: 'timeout', Reason: '' }))).toBe('claude: timeout')
  })
})

describe('addRequest', () => {
  it('trims fields and copies kinds', () => {
    const form = { ...emptyAddForm('claude'), name: ' claude-3 ', dir: '  ', model: ' opus ', kinds: ['review'], project: true }
    const req = addRequest(form)
    expect(req).toEqual({ CLI: 'claude', Name: 'claude-3', Dir: '', Description: '', Model: 'opus', Kinds: ['review'], Project: true })
    expect(req.Kinds).not.toBe(form.kinds)
  })
})

describe('lineLinks', () => {
  it('finds links and drops trailing punctuation', () => {
    expect(lineLinks('Open https://claude.ai/oauth?code=1. then paste')).toEqual([
      { text: 'Open ' }, { text: 'https://claude.ai/oauth?code=1', url: 'https://claude.ai/oauth?code=1' }, { text: '. then paste' },
    ])
  })
  it('returns plain text unchanged', () => {
    expect(lineLinks('Paste code here: ')).toEqual([{ text: 'Paste code here: ' }])
  })
  it('handles a line that is only a link', () => {
    expect(lineLinks('http://localhost:1455/auth')).toEqual([{ text: 'http://localhost:1455/auth', url: 'http://localhost:1455/auth' }])
  })
})
