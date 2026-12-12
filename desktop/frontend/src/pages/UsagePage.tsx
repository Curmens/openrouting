import { useEffect, useState } from 'react'
import { UsageService } from '../../bindings/openrouting/desktop'
import { BarList, StackedDays } from '../charts'
import { formatCompact, formatCount, formatDate } from '../format'
import Heatmap from '../Heatmap.tsx'
import type { Metric } from '../heatmap'
import { accountColor, rangeFor, totalsBy, yearChoices } from '../usage'

type Report = Awaited<ReturnType<typeof UsageService.Report>>
type Sessions = NonNullable<Awaited<ReturnType<typeof UsageService.DayDetail>>>

const breakdowns = [
  ['By account', 'ByAccount'], ['By model', 'ByModel'], ['By project', 'ByProject'],
] as const

function DayDetail({ date, selectedAccounts, accounts, onClose }: {
  date: string
  selectedAccounts: Set<string>
  accounts: { Name: string }[]
  onClose: () => void
}) {
  const [sessions, setSessions] = useState<Sessions>()
  const [error, setError] = useState<string>()
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    let ignore = false
    UsageService.DayDetail(date, selectedAccounts.size ? Array.from(selectedAccounts) : null, null).then(result => {
      if (!ignore) setSessions(result ?? [])
    }).catch((err: unknown) => {
      if (!ignore) setError(err instanceof Error ? err.message : String(err))
    })
    return () => { ignore = true }
  }, [date, selectedAccounts, attempt])

  return <section className="card">
    <div className="usage-card-heading">
      <h2>{formatDate(date)}</h2>
      <button type="button" onClick={onClose}>Close</button>
    </div>
    {error !== undefined ? <div className="usage-error" role="alert">
      {error} <button type="button" onClick={() => { setError(undefined); setAttempt(n => n + 1) }}>Retry</button>
    </div> : sessions === undefined ? <p role="status">Reading usage logs&hellip;</p>
      : sessions.length === 0 ? <p>No usage on this day.</p>
        : <div className="usage-table-scroll">
          <table className="usage-table">
            <thead><tr><th>Account</th><th>Project</th><th>Model</th><th>Messages</th><th>Tokens</th></tr></thead>
            <tbody>{sessions.map(session => <tr key={JSON.stringify([session.Account, session.Tool, session.Project, session.Model, session.Session])}>
              <td><span className="usage-dot" aria-hidden="true" style={{ background: accountColor(session.Account, accounts) }} />{session.Account}</td>
              <td>{session.Project}</td>
              <td>{session.Model}</td>
              <td className="num">{formatCount(session.Messages)}</td>
              <td className="num" title={`input ${formatCount(session.Input)} \u00b7 cache read ${formatCount(session.CacheRead)} \u00b7 cache write ${formatCount(session.CacheWrite)} \u00b7 output ${formatCount(session.Output)}`}>
                {formatCompact(session.Total)}
              </td>
            </tr>)}</tbody>
          </table>
        </div>}
  </section>
}

export default function UsagePage(_props: { projectID: string }) {
  const [choice, setChoice] = useState('12m')
  const [metric, setMetric] = useState<Metric>('all')
  const [selectedAccounts, setSelectedAccounts] = useState(() => new Set<string>())
  const [selectedDay, setSelectedDay] = useState<string>()
  const [report, setReport] = useState<Report>()
  const [accounts, setAccounts] = useState<NonNullable<Report['Accounts']>>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string>()
  const [refresh, setRefresh] = useState(0)
  const now = new Date()
  const today = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`

  useEffect(() => {
    let ignore = false
    const filter = selectedAccounts.size ? Array.from(selectedAccounts) : null
    setLoading(true)
    setError(undefined)
    UsageService.Report({ ...rangeFor(choice, today), Accounts: filter, Tools: null, WithoutCacheReads: metric === 'nocache' })
      .then(result => {
        if (ignore) return
        setReport(result)
        if (!filter) setAccounts(result.Accounts ?? [])
      })
      .catch((err: unknown) => {
        if (!ignore) setError(err instanceof Error ? err.message : String(err))
      })
      .finally(() => { if (!ignore) setLoading(false) })
    return () => { ignore = true }
  }, [choice, metric, selectedAccounts, refresh, today])

  const days = report?.Days ?? []
  const summary = report?.Summary
  const colorFor = (name: string) => accountColor(name, accounts)
  const reload = () => setRefresh(n => n + 1)

  return <section className="page usage-page">
    <div className="usage-controls">
      <select aria-label="Usage range" value={choice} onChange={event => {
        setChoice(event.target.value)
        setSelectedDay(undefined)
      }}>
        {yearChoices(today).map(year => <option key={year} value={year}>{year === '12m' ? 'Last 12 months' : year}</option>)}
      </select>
      <div className="usage-segment" role="group" aria-label="Token metric">
        <button type="button" aria-pressed={metric === 'all'} onClick={() => setMetric('all')}>All tokens</button>
        <button type="button" aria-pressed={metric === 'nocache'} onClick={() => setMetric('nocache')}>Without cache reads</button>
      </div>
      {accounts.length > 0 && <div className="usage-chips" role="group" aria-label="Filter by account">
        {accounts.map(({ Name }) => <button className="usage-chip" key={Name} type="button" aria-pressed={selectedAccounts.has(Name)}
          onClick={() => setSelectedAccounts(previous => {
            const next = new Set(previous)
            if (!next.delete(Name)) next.add(Name)
            return next
          })}>
          <span className="usage-dot" aria-hidden="true" style={{ background: colorFor(Name) }} />{Name}
        </button>)}
      </div>}
      <button type="button" onClick={reload}>Refresh</button>
      {report && <span className="usage-records">{formatCount(report.Records)} records</span>}
    </div>
    {loading ? <p role="status">Reading usage logs&hellip;</p>
      : error !== undefined ? <div className="card usage-error" role="alert">
        {error} <button type="button" onClick={reload}>Retry</button>
      </div>
        : summary && <>
          <dl className="usage-stats">
            <div className="card"><dt>Total tokens</dt><dd title={formatCount(summary.Total)}>{formatCompact(summary.Total)}</dd></div>
            <div className="card"><dt>Active days</dt><dd>{formatCount(summary.ActiveDays)}</dd></div>
            <div className="card"><dt>Busiest day</dt><dd>{summary.BusiestDate
              ? <>{formatDate(summary.BusiestDate, { day: 'numeric', month: 'short' })} <small>{formatCompact(summary.BusiestTotal)}</small></>
              : '\u2014'}</dd></div>
            <div className="card"><dt>Current streak</dt><dd>{formatCount(summary.CurrentStreak)} days</dd></div>
            <div className="card"><dt>Longest streak</dt><dd>{formatCount(summary.LongestStreak)} days</dd></div>
            <div className="card"><dt>openroute runs</dt><dd>{formatCount(days.reduce((sum, day) => sum + day.OpenrouteRuns, 0))}</dd></div>
          </dl>
          <section className="card">
            <h2>Daily tokens</h2>
            <Heatmap days={days} metric={metric} selected={selectedDay} onSelect={date => setSelectedDay(day => day === date ? undefined : date)} />
          </section>
          {selectedDay && <DayDetail key={selectedDay} date={selectedDay} accounts={accounts} selectedAccounts={selectedAccounts}
            onClose={() => setSelectedDay(undefined)} />}
          <div className="usage-breakdowns">
            {breakdowns.map(([heading, key]) => <section className="card" key={key}>
              <h2>{heading}</h2>
              {metric === 'nocache' && <p className="usage-note">includes cache reads</p>}
              <BarList items={totalsBy(days, key)} colorFor={key === 'ByAccount' ? colorFor : undefined} />
            </section>)}
          </div>
          <section className="card">
            <h2>Last 30 days</h2>
            <StackedDays days={days} accounts={accounts} />
          </section>
        </>}
  </section>
}
