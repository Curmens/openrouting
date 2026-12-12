import { Fragment, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Events } from '@wailsio/runtime'
import { ProjectsService, RunService } from '../../bindings/openrouting/desktop'
import type { BriefCheck, BriefFields, KindInfo, RunDone, RunOutput, RunSnapshot } from '../../bindings/openrouting/desktop'
import * as $events from '../../bindings/events'
import { lineTone, loadDraft, resultText, saveDraft, sizeTone } from '../run'

const fields = [
  ['Task', 'Task'], ['Context', 'Context'], ['DoneWhen', 'Done when'],
  ['Budget', 'Budget'], ['Evidence', 'Evidence required'],
] as const
const bytes = new Intl.NumberFormat('en-US')

export default function RunPage({ projectID }: { projectID: string }) {
  return <ProjectRunPage key={projectID} projectID={projectID} />
}

function ProjectRunPage({ projectID }: { projectID: string }) {
  const [root, setRoot] = useState<string | null | undefined>(projectID ? undefined : null)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!projectID) return
    let active = true
    ProjectsService.List().then((projects) => {
      if (active) setRoot(projects?.find((project) => project.ID === projectID)?.Root ?? null)
    }).catch((cause: unknown) => {
      if (active) setError(`Could not load projects: ${cause}`)
    })
    return () => { active = false }
  }, [projectID])

  if (!root) {
    return <div className="page"><div className="card">
      {error || (root === null ? 'Pick a project in the sidebar to run a brief there.' : 'Loading project…')}
    </div></div>
  }
  return <ProjectRun projectID={projectID} root={root} />
}

function ProjectRun({ projectID, root }: { projectID: string; root: string }) {
  const [draft, setDraft] = useState(() => loadDraft(projectID))
  const [kindName, setKindName] = useState(() => localStorage.getItem('openroute.kind'))
  const [kinds, setKinds] = useState<KindInfo[] | null>(null)
  const [statuses, setStatuses] = useState<Record<string, string | undefined> | null>(null)
  const [check, setCheck] = useState<BriefCheck | null>(null)
  const [checkError, setCheckError] = useState('')
  const [error, setError] = useState('')
  const [restoring, setRestoring] = useState(true)
  const [snapshot, setSnapshot] = useState<RunSnapshot | null>(null)
  const [showOutput, setShowOutput] = useState(false)
  const [confirm, setConfirm] = useState(false)
  const [starting, setStarting] = useState(false)
  const active = useRef(false)
  const earlyEvents = useRef<(RunOutput | RunDone)[] | null>(null)
  const form = useRef<HTMLFormElement>(null)

  const kind = kinds?.find(({ Name }) => Name === kindName) ?? kinds?.[0]
  const busy = restoring || starting || (snapshot !== null && snapshot.Done === null)
  const canRun = !busy && !!kind && check?.Problem === ''

  useEffect(() => {
    active.current = true
    let mounted = true
    let eventCount = 0
    const offOutput = Events.On($events.RunOutput, ({ data }) => {
      eventCount++
      earlyEvents.current?.push(data)
      setSnapshot((run) => run?.ID === data.ID
        ? { ...run, Lines: [...(run.Lines ?? []), ...(data.Lines ?? [])] } : run)
    })
    const offDone = Events.On($events.RunDone, ({ data }) => {
      eventCount++
      earlyEvents.current?.push(data)
      setSnapshot((run) => run?.ID === data.ID ? { ...run, Done: data } : run)
    })

    async function restore() {
      try {
        while (mounted) {
          const before = eventCount
          const run = await RunService.Latest()
          if (!mounted) return
          // Read again if an event arrived before the initial snapshot could be installed.
          if (before !== eventCount) continue
          if (run && (run.Done === null || run.Root === root)) {
            setSnapshot(run)
            setShowOutput(true)
          }
          break
        }
      } catch (cause) {
        if (mounted) setError(`Could not restore the latest run: ${cause}`)
      } finally {
        if (mounted) setRestoring(false)
      }
    }

    void restore()
    RunService.Kinds(root).then((result) => {
      if (mounted) setKinds(result ?? [])
    }).catch((cause: unknown) => {
      if (mounted) {
        setKinds([])
        setError(`Could not load kinds: ${cause}`)
      }
    })
    RunService.Statuses(root).then((result) => {
      if (mounted) setStatuses(result ?? {})
    }).catch(() => {
      if (mounted) setStatuses({})
    })
    return () => {
      mounted = false
      active.current = false
      offOutput()
      offDone()
    }
  }, [root])

  useEffect(() => {
    let current = true
    const timer = window.setTimeout(() => {
      RunService.Check(root, draft).then((result) => {
        if (current) setCheck(result)
      }).catch((cause: unknown) => {
        if (current) setCheckError(`Could not check the brief: ${cause}`)
      })
    }, 250)
    return () => {
      current = false
      window.clearTimeout(timer)
    }
  }, [root, draft])

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (!event.repeat && event.key === 'Enter' && (event.metaKey || event.ctrlKey) && form.current) {
        event.preventDefault()
        form.current.requestSubmit()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [])

  function updateDraft(field: keyof BriefFields, value: string) {
    const next = { ...draft, [field]: value }
    setCheck(null)
    setCheckError('')
    setDraft(next)
    saveDraft(projectID, next)
  }

  async function start(preview: boolean) {
    if (!kind || busy || earlyEvents.current || (!preview && !canRun)) return
    setStarting(true)
    setConfirm(false)
    setError('')
    // A fast preview can emit output and finish before Start returns its ID.
    const received: (RunOutput | RunDone)[] = []
    earlyEvents.current = received
    const started = new Date().toISOString()
    try {
      const id = await RunService.Start(root, kind.Name, draft, preview)
      if (!active.current) return
      const run: RunSnapshot = { ID: id, Root: root, Kind: kind.Name, Started: started, Preview: preview, Lines: [], Done: null }
      for (const event of received) {
        if (event.ID !== id) continue
        if ('Lines' in event) run.Lines?.push(...(event.Lines ?? []))
        else run.Done = event
      }
      setSnapshot(run)
      setShowOutput(true)
    } catch (cause) {
      if (active.current) setError(`Could not start ${preview ? 'preview' : 'run'}: ${cause}`)
    } finally {
      earlyEvents.current = null
      if (active.current) setStarting(false)
    }
  }

  async function cancel(id: number) {
    setError('')
    try {
      await RunService.Cancel(id)
    } catch (cause) {
      if (active.current) setError(`Could not cancel run: ${cause}`)
    }
  }

  if (showOutput && snapshot) {
    return <RunOutputView key={snapshot.ID} run={snapshot} error={error}
      onCancel={() => void cancel(snapshot.ID)} onEdit={() => { setError(''); setShowOutput(false) }} />
  }

  return <div className="page run-page">
    <form className="card run-composer" ref={form} onSubmit={(event) => {
      event.preventDefault()
      if (!canRun || confirm) return
      if (kind.Mode === 'write') setConfirm(true)
      else void start(false)
    }}>
      <div className="run-kinds" role="group" aria-label="Run kind">
        {kinds === null && <span>Loading kinds…</span>}
        {kinds?.map(({ Name, Description, Mode }) => (
          <button key={Name} type="button" title={Description} aria-pressed={kind?.Name === Name} onClick={() => {
            setConfirm(false)
            setKindName(Name)
            localStorage.setItem('openroute.kind', Name)
          }}>
            {Name} <small>{Mode}</small>
          </button>
        ))}
      </div>
      {kind && <div className="run-route" aria-label="Backend route">
        {kind.Route?.map(({ Backend, Text }, index) => {
          const status = statuses === null ? 'checking sign-in…' : statuses[Backend] ?? 'sign-in status unavailable'
          return <Fragment key={index}>
            {index > 0 && <span aria-hidden="true">&rarr;</span>}
            <span className="run-chip" title={status}>
              <span className={`run-dot${status.startsWith('signed in') ? ' run-good' : ''}`} role="img" aria-label={status} />
              {Text}
            </span>
          </Fragment>
        })}
      </div>}
      {fields.map(([field, label]) => <label key={field} className="run-field">
        {label}
        {field === 'Context'
          ? <textarea rows={8} value={draft[field]} onChange={(event) => updateDraft(field, event.target.value)} />
          : <input value={draft[field]} onChange={(event) => updateDraft(field, event.target.value)} />}
      </label>)}
      {check && <div className={`run-size run-size-${sizeTone(check)}`}>
        {bytes.format(check.Bytes)} bytes &middot; aim for under {bytes.format(check.Warn)} &middot; limit {bytes.format(check.Max)}
      </div>}
      {(check?.Problem || checkError) && <div className="run-warn" role="status">{check?.Problem || checkError}</div>}
      <div className="run-actions">
        <button type="button" disabled={busy || !kind} onClick={() => void start(true)}>Preview prompt</button>
        <button type="submit" className="run-primary" disabled={!canRun || confirm}>Run</button>
        {snapshot?.Done === null && <button type="button" onClick={() => { setConfirm(false); setShowOutput(true) }}>View output</button>}
      </div>
      {confirm && kind && <div className="card run-confirm">
        <div>Run {kind.Name} in write mode? It can edit files in {root}.</div>
        <div className="run-actions">
          <button type="button" autoFocus onClick={() => setConfirm(false)}>Cancel</button>
          <button type="button" className="run-primary" disabled={!canRun} onClick={() => void start(false)}>Run</button>
        </div>
      </div>}
      {error && <div className="run-warn" role="alert">{error}</div>}
    </form>
  </div>
}

function LiveTime({ started }: { started: string }) {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [])
  const seconds = Math.max(0, Math.floor((now - Date.parse(started)) / 1000))
  return <>running {Math.floor(seconds / 60)}:{String(seconds % 60).padStart(2, '0')}</>
}

function RunOutputView({ run, error, onCancel, onEdit }: {
  run: RunSnapshot; error: string; onCancel: () => void; onEdit: () => void
}) {
  const box = useRef<HTMLDivElement>(null)
  const following = useRef(!run.Preview)
  useLayoutEffect(() => {
    if (following.current && box.current) box.current.scrollTop = box.current.scrollHeight
  }, [run.Lines])

  const summary = run.Done && (run.Preview && !run.Done.Error && run.Done.Code === 0 && !run.Done.Cancelled
    ? 'prompt preview · nothing was sent' : resultText(run.Done))

  return <div className="page run-output-page">
    <div className="run-output-header">
      <strong>{run.Kind} &middot; {summary ?? <LiveTime started={run.Started} />}</strong>
      <div className="run-actions">
        {!run.Done && <button type="button" onClick={onCancel}>Cancel</button>}
        <button type="button" onClick={onEdit}>Edit brief</button>
      </div>
    </div>
    {error && <div className="run-warn" role="alert">{error}</div>}
    <div className="card run-output" aria-label="Run output" role="region" tabIndex={0} ref={box} onScroll={(event) => {
      const el = event.currentTarget
      following.current = !run.Preview && el.scrollHeight - el.scrollTop - el.clientHeight <= 2
    }}>
      {run.Lines?.map(({ Text, Stderr }, index) => (
        <div className={`run-line-${lineTone(Text, Stderr)}`} key={index}>{Text}</div>
      ))}
    </div>
  </div>
}
