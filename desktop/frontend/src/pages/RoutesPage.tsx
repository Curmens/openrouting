import { Fragment, useEffect, useState } from 'react'
import { RoutesService } from '../../bindings/openrouting/desktop'
import type { RouteKind, RouteStep, RoutesView } from '../../bindings/openrouting/desktop/models'
import { errorText } from '../format'
import { useProjectRoot } from '../project'
import { changed, editProblem, layerSets, moveRow, newRow, rowsFrom, sourceText, stepText, toEdits } from '../routes'
import type { StepRow } from '../routes'

export default function RoutesPage({ projectID }: { projectID: string }) {
  const { root, error } = useProjectRoot(projectID)
  if (root === undefined || root === null || error) {
    return <div className="page"><p className="history-muted">{error || (root === null ? 'This project is no longer known; pick another in the sidebar.' : 'Loading project…')}</p></div>
  }
  return <ProjectRoutes key={projectID} root={root} />
}

function ProjectRoutes({ root }: { root: string }) {
  const [view, setView] = useState<RoutesView | null>(null)
  const [project, setProject] = useState(false)
  const [editing, setEditing] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  useEffect(() => {
    let active = true
    RoutesService.List(root).then(
      (result) => { if (active) setView(result) },
      (cause) => { if (active) setError(`Could not load routes: ${errorText(cause)}`) },
    )
    return () => { active = false }
  }, [root])

  if (!view) {
    return <div className="page">{error ? <p className="routes-error" role="alert">{error}</p> : <p className="history-muted">Loading routes…</p>}</div>
  }
  const layer = project ? 'project' : 'global'

  function saved(next: RoutesView, message: string) {
    setView(next)
    setEditing('')
    setError('')
    setNotice(message)
  }

  return (
    <div className="page routes-page">
      <div className="routes-toolbar">
        <p className="history-muted">Each kind of task tries its route's backends in order and falls back to the next one when a backend is unavailable.</p>
        {view.Project && <div className="usage-segment" role="group" aria-label="Config to change">
          <button type="button" aria-pressed={!project} onClick={() => { setProject(false); setEditing('') }}>Global config</button>
          <button type="button" aria-pressed={project} onClick={() => { setProject(true); setEditing('') }}>This project</button>
        </div>}
      </div>
      <p className="history-muted">
        {view.Project
          ? project
            ? `Changes go to ${view.Project}'s project config and replace the global route there.`
            : 'Changes go to the global config and apply to every project that does not set its own route.'
          : 'Changes go to the global config. Pick a project in the sidebar to give it its own routes.'}
      </p>
      {error && <p className="routes-error" role="alert">{error}</p>}
      {notice && <p role="status">{notice}</p>}
      {(view.Kinds ?? []).map((kind) => (
        <KindCard key={kind.Name} kind={kind} root={root} project={project} layer={layer} backends={view.Backends ?? []}
          editing={editing === kind.Name} onEdit={() => { setNotice(''); setEditing(kind.Name) }} onCancel={() => setEditing('')}
          onSaved={saved} />
      ))}
    </div>
  )
}

type CardProps = {
  kind: RouteKind
  root: string
  project: boolean
  layer: string
  backends: string[]
  editing: boolean
  onEdit: () => void
  onCancel: () => void
  onSaved: (view: RoutesView, message: string) => void
}

function KindCard({ kind, root, project, layer, backends, editing, onEdit, onCancel, onSaved }: CardProps) {
  const shadowed = !project && kind.ProjectSets
  return (
    <section className="card routes-kind" aria-labelledby={`kind-${kind.Name}`}>
      <div className="routes-kind-head">
        <h2 id={`kind-${kind.Name}`}>{kind.Name} <small className="history-muted">{kind.Mode}</small></h2>
        <span className="history-muted">{sourceText(kind.Source)}</span>
        {!editing && <button type="button" onClick={onEdit}>Edit</button>}
      </div>
      {kind.Description && <p className="history-muted">{kind.Description}</p>}
      {!editing && <div className="run-route routes-steps" aria-label={`${kind.Name} route`}>
        {(kind.Steps ?? []).map((step, index) => <Fragment key={index}>
          {index > 0 && <span aria-hidden="true">&rarr;</span>}
          <span className="run-chip">{stepText(step)}</span>
        </Fragment>)}
      </div>}
      {shadowed && <p className="history-muted">This project sets its own route for {kind.Name}, so changes to the global route do not apply here.</p>}
      {editing && <RouteEditor kind={kind} root={root} project={project} layer={layer} backends={backends} onCancel={onCancel} onSaved={onSaved} />}
    </section>
  )
}

function RouteEditor({ kind, root, project, layer, backends, onCancel, onSaved }: Omit<CardProps, 'editing' | 'onEdit'>) {
  const [base, setBase] = useState<RouteStep[] | null>(null)
  const [rows, setRows] = useState<StepRow[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let active = true
    RoutesService.LayerRoute(root, kind.Name, project).then(
      (steps) => { if (active) { setBase(steps ?? []); setRows(rowsFrom(steps)) } },
      (cause) => { if (active) setError(`Could not load the route: ${errorText(cause)}`) },
    )
    return () => { active = false }
  }, [root, kind.Name, project])

  if (base === null) return error ? <p className="routes-error" role="alert">{error}</p> : <p className="history-muted">Loading…</p>

  const problem = editProblem(rows)
  const dirty = changed(rows, base)
  const update = (index: number, patch: Partial<StepRow>) => setRows(rows.map((row, i) => i === index ? { ...row, ...patch } : row))

  async function save() {
    if (problem || !dirty || busy) return
    setBusy(true)
    setError('')
    try {
      onSaved(await RoutesService.Save(root, kind.Name, project, toEdits(rows)), `Saved ${kind.Name}'s route to the ${layer} config.`)
    } catch (cause) {
      setError(errorText(cause))
      setBusy(false)
    }
  }

  async function reset() {
    setBusy(true)
    setError('')
    try {
      onSaved(await RoutesService.Reset(root, kind.Name, project), `The ${layer} config no longer sets ${kind.Name}'s route; it uses the one below it.`)
    } catch (cause) {
      setError(errorText(cause))
      setBusy(false)
    }
  }

  const unused = backends.find((name) => !rows.some((row) => row.backend === name)) ?? backends[0] ?? ''

  return (
    <div className="routes-editor">
      <p className="history-muted">
        {layerSets(kind, project) ? `Editing the ${layer} config's route for ${kind.Name}.` : `The ${layer} config does not set ${kind.Name}'s route yet; saving gives it its own copy.`}
      </p>
      <ol className="routes-rows">
        {rows.map((row, index) => (
          <li key={row.key} className="routes-row">
            <span className="routes-pos num">{index + 1}</span>
            <select aria-label={`Step ${index + 1} backend`} value={row.backend} onChange={(event) => update(index, { backend: event.target.value })}>
              {!backends.includes(row.backend) && <option value={row.backend}>{row.backend || 'choose…'}</option>}
              {backends.map((name) => <option key={name} value={name}>{name}</option>)}
            </select>
            <input aria-label={`Step ${index + 1} model`} value={row.model} placeholder="default model" autoComplete="off" spellCheck={false}
              onChange={(event) => update(index, { model: event.target.value })} />
            {(row.agent || row.env) && <span className="history-muted routes-extra">{stepText({ Text: '', Agent: row.agent, Env: row.env }).trim()}</span>}
            <span className="routes-row-actions">
              <button type="button" aria-label={`Move step ${index + 1} up`} disabled={index === 0} onClick={() => setRows(moveRow(rows, index, -1))}>&uarr;</button>
              <button type="button" aria-label={`Move step ${index + 1} down`} disabled={index === rows.length - 1} onClick={() => setRows(moveRow(rows, index, 1))}>&darr;</button>
              <button type="button" aria-label={`Remove step ${index + 1}`} onClick={() => setRows(rows.filter((_, i) => i !== index))}>&times;</button>
            </span>
          </li>
        ))}
      </ol>
      <div className="routes-editor-actions">
        <button type="button" disabled={!unused} onClick={() => setRows([...rows, newRow(unused)])}>Add step</button>
        <span className="routes-spacer" />
        {layerSets(kind, project) && <button type="button" disabled={busy} onClick={reset}>Use the inherited route</button>}
        <button type="button" onClick={onCancel}>Cancel</button>
        <button type="button" className="accounts-primary" disabled={busy || !!problem || !dirty} onClick={save}>Save</button>
      </div>
      {(error || (dirty && problem)) && <p className="routes-error" role="alert">{error || problem}</p>}
    </div>
  )
}
