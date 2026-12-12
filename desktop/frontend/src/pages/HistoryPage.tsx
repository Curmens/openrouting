import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { HistoryService } from '../../bindings/openrouting/desktop'
import { formatCompact, formatCount } from '../format'
import { groupTotals, runTotals, shortTime, statusTone } from '../history'
import type { RunInfo } from '../history'

export default function HistoryPage({ projectID }: { projectID: string }) {
  return <ProjectHistory key={projectID} projectID={projectID} />
}

function ProjectHistory({ projectID }: { projectID: string }) {
  const [runs, setRuns] = useState<RunInfo[] | null>(null)
  const [notes, setNotes] = useState<string[]>([])
  const [runVersion, setRunVersion] = useState(0)
  const [noteVersion, setNoteVersion] = useState(0)
  const [runError, setRunError] = useState('')
  const [noteError, setNoteError] = useState('')
  const [selected, setSelected] = useState<RunInfo | null>(null)
  const [draft, setDraft] = useState('')
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    let active = true
    HistoryService.Runs(projectID).then(
      result => { if (active) setRuns(result ?? []) },
      error => { if (active) setRunError(`Could not load runs: ${error}`) },
    )
    return () => { active = false }
  }, [projectID, runVersion])

  useEffect(() => {
    if (!projectID) return
    let active = true
    HistoryService.Notes(projectID).then(
      result => { if (active) setNotes(result ?? []) },
      error => { if (active) setNoteError(`Could not load notes: ${error}`) },
    )
    return () => { active = false }
  }, [projectID, noteVersion])

  function refresh() {
    setRunError('')
    setNoteError('')
    setSelected(null)
    setRunVersion(version => version + 1)
    setNoteVersion(version => version + 1)
  }

  async function addNote(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const note = draft.trim()
    if (!note || saving) return
    setSaving(true)
    setNoteError('')
    try {
      await HistoryService.AddNote(projectID, note)
      setDraft('')
      setNoteError('')
      setNoteVersion(version => version + 1)
    } catch (error) {
      setNoteError(`Could not add note: ${error}`)
    } finally {
      setSaving(false)
    }
  }

  const totals = runTotals(runs ?? [])
  const groups = groupTotals(runs ?? [])
  const now = new Date()
  const today = [now.getFullYear(), now.getMonth() + 1, now.getDate()]
    .map(part => String(part).padStart(2, '0')).join('-')
  const olderNotes = notes.length - 8

  return (
    <section className="page history-page">
      <div className="history-toolbar">
        <p className="history-muted num">
          {formatCount(totals.runs)} {totals.runs === 1 ? 'run' : 'runs'} · {formatCount(totals.done)} done · {formatCount(totals.fallbacks)} used a fallback · {formatCount(Math.round(totals.seconds))}s total
        </p>
        <button type="button" onClick={refresh}>Refresh</button>
      </div>

      <section className="card">
        <h2>Totals</h2>
        <div className="history-scroll">
          <table className="history-table" aria-label="Totals">
            <thead>
              <tr><th>Backend</th><th>Kind</th><th>Runs</th><th>Done</th><th>Secs</th><th>Tokens</th></tr>
            </thead>
            <tbody>
              {groups.map(group => (
                <tr key={JSON.stringify([group.backend, group.kind])}>
                  <td>{group.backend}</td><td>{group.kind}</td>
                  <td className="num">{formatCount(group.runs)}</td>
                  <td className="num">{formatCount(group.done)}</td>
                  <td className="num">{formatCount(Math.round(group.seconds))}</td>
                  <td className="num">{formatCompact(group.tokens)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="card">
        <h2>Runs</h2>
        {runError && <p role="alert">{runError}</p>}
        {!runs && !runError && <p className="history-muted">Loading runs…</p>}
        {runs?.length === 0 && !runError && (
          <p className="history-muted">No routed runs yet. Runs started with <code>openroute run</code> (or the Run tab, coming next) appear here.</p>
        )}
        {!!runs?.length && (
          <div className="history-scroll">
            <table className="history-table" aria-label="Runs">
              <thead>
                <tr>
                  <th>Time</th>{!projectID && <th>Project</th>}<th>Kind</th><th>Backend</th><th>Model</th>
                  <th>Result</th><th>Exit</th><th>Secs</th><th>Tokens</th><th>Fallbacks</th>
                </tr>
              </thead>
              <tbody>
                {runs.map((run, index) => (
                  <tr key={index} className="history-run" tabIndex={0} data-selected={selected === run}
                    onClick={() => setSelected(run)}
                    onKeyDown={event => { if (event.key === 'Enter') setSelected(run) }}>
                    <td className="num">{shortTime(run.Time, today)}</td>
                    {!projectID && <td>{run.ProjectName}</td>}
                    <td>{run.Kind}</td><td>{run.Backend}</td><td>{run.Model || '—'}</td>
                    <td>
                      {run.Status || run.Outcome ? (
                        <span className="history-status" data-tone={statusTone(run)}>{run.Status || run.Outcome}</span>
                      ) : '—'}
                    </td>
                    <td className="num">{run.Exit}</td>
                    <td className="num">{formatCount(Math.round(run.Seconds))}</td>
                    <td className="num" title={run.TokenText}>{formatCompact(run.TokenTotal)}</td>
                    <td className="num">{formatCount(run.Fallbacks?.length ?? 0)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {selected && <RunDetails run={selected} />}
      </section>

      {projectID ? (
        <section className="card">
          <h2>Notes</h2>
          {notes.length > 0 && (
            <ul className="history-notes">
              {notes.slice(-8).reverse().map((line, index) => <li key={index}>{line.replace(/^- /, '')}</li>)}
            </ul>
          )}
          {olderNotes > 0 && <p className="history-muted">({formatCount(olderNotes)} older in memory.md)</p>}
          <form className="history-note-form" onSubmit={addNote}>
            <input type="text" aria-label="Note" value={draft} disabled={saving} onChange={event => setDraft(event.target.value)} />
            <button type="submit" disabled={saving || !draft.trim()}>Add note</button>
          </form>
          {noteError && <p role="alert">{noteError}</p>}
        </section>
      ) : <p className="history-muted">Pick a project in the sidebar to see and add its notes.</p>}
    </section>
  )
}

function RunDetails({ run }: { run: RunInfo }) {
  const { Fallbacks, ...fields } = run
  return (
    <section className="history-detail">
      <h3>Run details</h3>
      <dl>
        {Object.entries(fields).map(([name, value]) => (
          <div key={name}><dt>{name}</dt><dd>{value === '' ? '—' : value}</dd></div>
        ))}
        <div>
          <dt>Fallbacks</dt>
          <dd>{Fallbacks?.length ? <ul>{Fallbacks.map((item, index) => <li key={index}>{item}</li>)}</ul> : 'No fallbacks'}</dd>
        </div>
      </dl>
    </section>
  )
}
