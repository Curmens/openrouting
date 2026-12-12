import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { AccountsService } from '../../bindings/openrouting/desktop'
import type { AccountRow, AccountStatus, AccountsView } from '../../bindings/openrouting/desktop/models'
import { addRequest, emptyAddForm, statusText, testResultText, tildePath } from '../accounts'
import type { AddForm } from '../accounts'
import { errorText } from '../format'
import { useProjectRoot } from '../project'
import LoginDialog from '../LoginDialog'

export default function AccountsPage({ projectID }: { projectID: string }) {
  const { root, error } = useProjectRoot(projectID)
  if (root === undefined || root === null || error) {
    return <div className="page"><p className="history-muted">{error || (root === null ? 'This project is no longer known; pick another in the sidebar.' : 'Loading project…')}</p></div>
  }
  return <ProjectAccounts key={projectID} root={root} />
}

type Statuses = { [name: string]: AccountStatus | undefined }

function ProjectAccounts({ root }: { root: string }) {
  const [view, setView] = useState<AccountsView | null>(null)
  const [statuses, setStatuses] = useState<Statuses | null>(null)
  const [statusVersion, setStatusVersion] = useState(0)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [added, setAdded] = useState('')
  const [testing, setTesting] = useState<string[]>([])
  const [results, setResults] = useState<string[]>([])
  const [confirm, setConfirm] = useState<AccountRow | null>(null)
  const [busy, setBusy] = useState(false)
  const [form, setForm] = useState<AddForm>(emptyAddForm())
  const [signIn, setSignIn] = useState('')

  useEffect(() => {
    let active = true
    AccountsService.List(root).then(
      (result) => {
        if (!active) return
        setView(result)
        setForm((current) => current.cli ? current : emptyAddForm(result.CLIs?.[0]?.Name ?? ''))
      },
      (cause) => { if (active) setError(`Could not load accounts: ${errorText(cause)}`) },
    )
    return () => { active = false }
  }, [root])

  useEffect(() => {
    let active = true
    setStatuses(null)
    AccountsService.Statuses(root).then(
      (result) => { if (active) setStatuses(result ?? {}) },
      (cause) => { if (active) { setStatuses({}); setError(`Could not check sign-in: ${errorText(cause)}`) } },
    )
    return () => { active = false }
  }, [root, statusVersion])

  async function test(name: string) {
    setTesting((list) => [...list, name])
    try {
      const result = await AccountsService.Test(root, name, '')
      setResults((list) => [testResultText(name, result), ...list.filter((line) => !line.startsWith(`${name}: `))])
    } catch (cause) {
      setResults((list) => [`${name}: ${errorText(cause)}`, ...list.filter((line) => !line.startsWith(`${name}: `))])
    } finally {
      setTesting((list) => list.filter((item) => item !== name))
    }
  }

  async function remove(row: AccountRow) {
    setBusy(true)
    setError('')
    try {
      setView(await AccountsService.Remove(root, row.Name, row.Source === 'project'))
      setNotice(`Removed ${row.Name} from the ${row.Source} config.`)
      setAdded('')
      setConfirm(null)
    } catch (cause) {
      setError(`Could not remove ${row.Name}: ${errorText(cause)}`)
    } finally {
      setBusy(false)
    }
  }

  async function add(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const req = addRequest(form)
    if (!req.Name || busy) return
    setBusy(true)
    setError('')
    try {
      setView(await AccountsService.Add(root, req))
      setForm(emptyAddForm(form.cli))
      setNotice('')
      setAdded(req.Name)
      setStatusVersion((version) => version + 1)
    } catch (cause) {
      setError(`Could not add ${req.Name}: ${errorText(cause)}`)
    } finally {
      setBusy(false)
    }
  }

  function closeSignIn() {
    setSignIn('')
    setStatusVersion((version) => version + 1)
  }

  if (!view) {
    return <div className="page">{error ? <p role="alert">{error}</p> : <p className="history-muted">Loading accounts…</p>}</div>
  }
  const accounts = view.Accounts ?? []
  const kinds = view.Kinds ?? []
  const clis = view.CLIs ?? []

  return (
    <div className="page accounts-page">
      <p className="history-muted">
        {view.Project
          ? `Accounts for ${view.Project} · global config ${tildePath(view.GlobalPath)} · project config ${tildePath(view.ProjectPath)}`
          : `Global config ${tildePath(view.GlobalPath)} · pick a project in the sidebar to see its own accounts`}
      </p>
      {error && <p className="accounts-error" role="alert">{error}</p>}
      {notice && <p role="status">{notice}</p>}
      {added && <p className="accounts-added" role="status">
        Added {added}. <button type="button" onClick={() => setSignIn(added)}>Sign in</button>
      </p>}

      <section className="card">
        <div className="history-scroll">
          <table className="history-table accounts-table">
            <thead>
              <tr><th>Account</th><th>CLI</th><th>Login folder</th><th>Saved in</th><th>Status</th><th>Used by</th><th><span className="sr-only">Actions</span></th></tr>
            </thead>
            <tbody>
              {accounts.map((row) => {
                const status = statuses ? statuses[row.Name] ?? { State: 'unknown', Detail: '', SignedIn: false } : undefined
                const kindsText = (row.Kinds ?? []).join(', ') || '—'
                return [
                  <tr key={row.Name}>
                    <td>
                      <div className="accounts-name">{row.Name}</div>
                      {row.Description && <div className="history-muted accounts-desc">{row.Description}</div>}
                    </td>
                    <td>{row.CLI || '—'}</td>
                    <td>{row.Login}</td>
                    <td>{row.Source}</td>
                    <td title={status?.Detail || undefined}>
                      <span className="accounts-status">
                        <span className={`run-dot${status?.SignedIn ? ' run-good' : ''}`} aria-hidden="true" />
                        {statusText(status)}
                      </span>
                    </td>
                    <td className="accounts-kinds">{kindsText}</td>
                    <td className="accounts-actions">
                      {row.CanSignIn && <button type="button" onClick={() => setSignIn(row.Name)}>Sign in</button>}
                      <button type="button" disabled={testing.includes(row.Name)} onClick={() => test(row.Name)}>
                        {testing.includes(row.Name) ? 'Testing…' : 'Test'}
                      </button>
                      {row.Removable && <button type="button" onClick={() => setConfirm(row)}>Remove</button>}
                    </td>
                  </tr>,
                  confirm?.Name === row.Name && <tr key={`${row.Name}-confirm`} className="accounts-confirm">
                    <td colSpan={7}>
                      <ConfirmRemove row={row} busy={busy} onCancel={() => setConfirm(null)} onRemove={() => remove(row)} />
                    </td>
                  </tr>,
                ]
              })}
            </tbody>
          </table>
        </div>
        {results.length > 0 && <ul className="accounts-results" aria-live="polite">
          {results.map((line) => <li key={line}>{line}</li>)}
        </ul>}
        <p className="history-muted accounts-hint">Test sends a tiny read-only brief to the account from an empty folder.</p>
      </section>

      <form className="card accounts-add" onSubmit={add}>
        <h2>Add account</h2>
        <p className="history-muted">A second login for a CLI: a backend with its own login folder.</p>
        <div className="accounts-add-grid">
          <label className="run-field">CLI
            <select value={form.cli} onChange={(event) => setForm({ ...form, cli: event.target.value })}>
              {clis.map((cli) => <option key={cli.Name} value={cli.Name}>{cli.Name}</option>)}
            </select>
          </label>
          <label className="run-field">Name
            <input value={form.name} placeholder={`${form.cli || 'claude'}-2`} autoComplete="off" spellCheck={false}
              onChange={(event) => setForm({ ...form, name: event.target.value })} />
          </label>
          <label className="run-field">Login folder
            <input value={form.dir} placeholder={`~/.${form.name.trim() || 'NAME'}`} autoComplete="off" spellCheck={false}
              onChange={(event) => setForm({ ...form, dir: event.target.value })} />
          </label>
          <label className="run-field"><span>Model <small className="history-muted">optional</small></span>
            <input value={form.model} placeholder="CLI default" autoComplete="off" spellCheck={false}
              onChange={(event) => setForm({ ...form, model: event.target.value })} />
          </label>
          <label className="run-field accounts-wide"><span>Description <small className="history-muted">optional</small></span>
            <input value={form.description} onChange={(event) => setForm({ ...form, description: event.target.value })} />
          </label>
        </div>
        <fieldset className="accounts-fieldset">
          <legend>Use in <small className="history-muted">adds it as the last step of these routes</small></legend>
          {kinds.map((kind) => (
            <label key={kind} className="accounts-check">
              <input type="checkbox" checked={form.kinds.includes(kind)} onChange={(event) => setForm({
                ...form, kinds: event.target.checked ? [...form.kinds, kind] : form.kinds.filter((item) => item !== kind),
              })} />
              {kind}
            </label>
          ))}
        </fieldset>
        {view.Project && <fieldset className="accounts-fieldset">
          <legend>Save in</legend>
          <label className="accounts-check">
            <input type="radio" name="scope" checked={!form.project} onChange={() => setForm({ ...form, project: false })} />
            Global config: every project
          </label>
          <label className="accounts-check">
            <input type="radio" name="scope" checked={form.project} onChange={() => setForm({ ...form, project: true })} />
            Project config: only {view.Project}
          </label>
        </fieldset>}
        <div>
          <button type="submit" className="accounts-primary" disabled={busy || !form.name.trim() || !form.cli}>Add account</button>
        </div>
      </form>

      {signIn && <LoginDialog root={root} name={signIn} onClose={closeSignIn} />}
    </div>
  )
}

function ConfirmRemove({ row, busy, onCancel, onRemove }: { row: AccountRow; busy: boolean; onCancel: () => void; onRemove: () => void }) {
  const cancel = useRef<HTMLButtonElement>(null)
  useEffect(() => { cancel.current?.focus() }, [])
  return (
    <div className="accounts-confirm-box" role="group" aria-label={`Remove ${row.Name}`}>
      <span>Remove {row.Name} from the {row.Source} config? Its route steps are removed too; the login folder is left as it is.</span>
      <button type="button" ref={cancel} onClick={onCancel}>Cancel</button>
      <button type="button" className="accounts-danger" disabled={busy} onClick={onRemove}>Remove</button>
    </div>
  )
}
