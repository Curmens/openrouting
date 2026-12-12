import { useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import type { KeyboardEvent } from 'react'
import type { Day } from '../bindings/openrouting/internal/usage/models'
import { buildWeeks, dayValue, levelOf, monthLabels, thresholds, tooltipLines } from './heatmap'
import type { Metric } from './heatmap'

const gutter = 28
const top = 18
const emptyDay: Omit<Day, 'Date'> = {
  Input: 0, CacheWrite: 0, CacheRead: 0, Output: 0, Total: 0, Messages: 0, Sessions: 0,
  ByAccount: null, ByModel: null, ByProject: null, OpenrouteRuns: 0, OpenrouteTokens: 0,
}

export default function Heatmap({ days, metric, selected, onSelect }: {
  days: Day[]
  metric: Metric
  selected?: string
  onSelect: (date: string) => void
}) {
  const wrapRef = useRef<HTMLDivElement>(null)
  const scrollRef = useRef<HTMLDivElement>(null)
  const tipRef = useRef<HTMLDivElement>(null)
  const tipId = useId()
  const [width, setWidth] = useState<number | null>(null)
  const [focused, setFocused] = useState<string | null>(null)
  const [anchor, setAnchor] = useState<SVGRectElement | null>(null)
  const from = days[0]?.Date
  const to = days[days.length - 1]?.Date
  const weeks = from && to ? buildWeeks(from, to) : []
  const hasWeeks = weeks.length > 0
  const measured = width !== null
  const cell = measured && hasWeeks
    ? Math.min(16, Math.max(10, Math.floor((width - gutter) / weeks.length) - 3))
    : 10
  const step = cell + 3
  const swatch = Math.min(cell, 12)
  const dates = weeks.flat().filter((date): date is string => date !== null)
  const byDate = new Map(days.map(d => [d.Date, d]))
  const cutoffs = thresholds(days.map(d => dayValue(d, metric)))
  const tabDate = [focused, selected, to].find(date => date && dates.includes(date))
  const tipDate = anchor?.dataset.date
  const linesFor = (date: string) => tooltipLines(byDate.get(date) ?? { ...emptyDay, Date: date }, metric)
  const showTip = !!tipDate && dates.includes(tipDate)

  function positionTip() {
    const tip = tipRef.current
    const wrap = wrapRef.current
    if (!tip || !wrap || !anchor) return

    const bounds = wrap.getBoundingClientRect()
    const rect = anchor.getBoundingClientRect()
    const centered = (rect.left + rect.right) / 2 - bounds.left - tip.offsetWidth / 2
    const above = rect.top - bounds.top - tip.offsetHeight - 4
    tip.style.left = `${Math.max(0, Math.min(centered, bounds.width - tip.offsetWidth))}px`
    tip.style.top = `${above >= 0 ? above : rect.bottom - bounds.top + 4}px`
    tip.style.visibility = rect.right <= bounds.left || rect.left >= bounds.right ? 'hidden' : 'visible'
  }

  useLayoutEffect(() => {
    const wrap = wrapRef.current
    if (!hasWeeks || !wrap) {
      setWidth(null)
      return
    }

    const measure = () => setWidth(wrap.clientWidth)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(wrap)
    return () => observer.disconnect()
  }, [hasWeeks])

  useLayoutEffect(() => {
    const scroll = scrollRef.current
    if (measured && scroll && scroll.scrollWidth > scroll.clientWidth) {
      scroll.scrollLeft = scroll.scrollWidth - scroll.clientWidth
    }
  }, [measured, from, to])

  useLayoutEffect(positionTip)

  useEffect(() => {
    if (!showTip) return
    function dismiss(event: globalThis.KeyboardEvent) {
      if (event.key === 'Escape') setAnchor(null)
    }
    window.addEventListener('keydown', dismiss)
    return () => window.removeEventListener('keydown', dismiss)
  }, [showTip])

  function handleKey(event: KeyboardEvent<SVGRectElement>, date: string) {
    let offset: number
    switch (event.key) {
      case 'ArrowUp': offset = -1; break
      case 'ArrowDown': offset = 1; break
      case 'ArrowLeft': offset = -7; break
      case 'ArrowRight': offset = 7; break
      case 'Enter':
      case ' ':
        event.preventDefault()
        onSelect(date)
        return
      default: return
    }
    event.preventDefault()
    const next = dates[dates.indexOf(date) + offset]
    if (next) event.currentTarget.ownerSVGElement?.querySelector<SVGRectElement>(`[data-date="${next}"]`)?.focus()
  }

  if (!weeks.length) return null

  return (
    <div className="heat-wrap" ref={wrapRef}>
      <div className="heat-scroll" ref={scrollRef} onScroll={positionTip}>
        <div className="heat-content">
          <svg role="img" aria-label="Daily token usage heatmap"
            width={gutter + Math.max(2, weeks.length) * step} height={top + 7 * step}>
            {monthLabels(weeks).map(({ col, label }) => (
              <text key={col} x={gutter + col * step} y={11}>{label}</text>
            ))}
            {(['Mon', 'Wed', 'Fri'] as const).map((label, i) => (
              <text key={label} x={0} y={top + (i * 2 + 1) * step + cell / 2}
                dominantBaseline="central">{label}</text>
            ))}
            {weeks.map((week, col) => week.map((date, row) => {
              if (!date) return null
              const day = byDate.get(date)
              const level = levelOf(day ? dayValue(day, metric) : 0, cutoffs)
              return (
                <rect key={date} data-date={date} role="button"
                  x={gutter + col * step} y={top + row * step}
                  width={cell} height={cell} rx={2} fill={`var(--heat-${level})`}
                  stroke={date === selected ? 'var(--text)' : undefined} strokeWidth={1.5}
                  tabIndex={date === tabDate ? 0 : -1} aria-label={linesFor(date)[0]}
                  aria-describedby={date === tipDate ? tipId : undefined}
                  onMouseEnter={event => setAnchor(event.currentTarget)}
                  onMouseLeave={() => setAnchor(null)}
                  onFocus={event => { setFocused(date); setAnchor(event.currentTarget) }}
                  onBlur={() => { setFocused(null); setAnchor(null) }}
                  onKeyDown={event => handleKey(event, date)} onClick={() => onSelect(date)} />
              )
            }))}
          </svg>
          <div className="heat-legend">
            <span>Less</span>
            {[0, 1, 2, 3, 4].map(level => (
              <span key={level} aria-hidden="true"
                style={{ background: `var(--heat-${level})`, width: swatch, height: swatch }} />
            ))}
            <span>More</span>
          </div>
        </div>
      </div>
      {showTip && (
        <div id={tipId} role="tooltip" className="heat-tip" ref={tipRef}>
          {linesFor(tipDate).map((line, i) => <div key={i}>{line}</div>)}
        </div>
      )}
    </div>
  )
}
