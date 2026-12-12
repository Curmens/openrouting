import { useState } from 'react'
import type { Day } from '../bindings/openrouting/internal/usage/models'
import { formatCompact, formatCount, formatDate } from './format'
import { accountColor } from './usage'

export function BarList({ items, colorFor }: {
  items: { name: string; value: number }[]
  colorFor?: (name: string) => string
}) {
  const max = Math.max(1, ...items.map(item => item.value))
  return <ul className="usage-bars">
    {items.map(({ name, value }, index) => (
      <li key={index} title={`${name}: ${formatCount(value)}`}>
        <span className="usage-bar-name">{name}</span>
        <span className="usage-bar-track" aria-hidden="true">
          <span style={{ width: `${value / max * 100}%`, background: colorFor?.(name) ?? 'var(--series-1)' }} />
        </span>
        <span className="usage-bar-value num">{formatCompact(value)}</span>
      </li>
    ))}
  </ul>
}

export function StackedDays({ days, accounts }: { days: Day[]; accounts: { Name: string }[] }) {
  const [hovered, setHovered] = useState<string>()
  const columns = days.slice(-30).map(day => ({
    date: day.Date,
    segments: accounts.map(({ Name }) => ({ name: Name, value: day.ByAccount?.[Name] ?? 0 }))
      .filter(({ value }) => value > 0),
  })).map(column => ({ ...column, total: column.segments.reduce((sum, segment) => sum + segment.value, 0) }))
  const width = 720
  const axis = 48
  const plotWidth = width - axis - 24
  const bottom = 136
  const height = 122
  const step = plotWidth / Math.max(columns.length, 1)
  const barWidth = Math.min(16, step - 2)
  const max = Math.max(2, ...columns.map(column => column.total))
  const topTick = Math.ceil(max / 2) * 2
  const center = (i: number) => axis + (i + 0.5) * step
  const tipIndex = columns.findIndex(column => column.date === hovered)
  const tip = columns[tipIndex]
  const tipX = center(tipIndex) / width * 100

  return <>
    <div className="usage-stack-scroll">
      <div className="usage-stack-plot">
        <svg viewBox={`0 0 ${width} 160`} role="img" aria-label="Daily tokens by account for the last 30 days"
          onMouseLeave={() => setHovered(undefined)}>
          {[topTick, topTick / 2, 0].map(tick => {
            const y = bottom - tick / topTick * height
            return <g key={tick}>
              <line x1={axis} x2={axis + plotWidth} y1={y} y2={y} />
              <text x={axis - 7} y={y} textAnchor="end" dominantBaseline="middle">{formatCompact(tick)}</text>
            </g>
          })}
          {columns.map(({ date, segments, total }, i) => {
            const x = center(i) - barWidth / 2
            const stackHeight = total / topTick * height
            const gap = Math.min(2, stackHeight / Math.max(1, segments.length * 2))
            const fillHeight = stackHeight - gap * Math.max(0, segments.length - 1)
            let y = bottom
            return <g key={date} onMouseEnter={() => setHovered(date)} onMouseLeave={() => setHovered(undefined)}>
              {segments.map(({ name, value }, j) => {
                const h = value / total * fillHeight
                y -= h
                const top = y
                y -= gap
                const fill = accountColor(name, accounts)
                if (j < segments.length - 1) return <rect key={name} x={x} y={top} width={barWidth} height={h} fill={fill} />
                const r = Math.min(2, h, barWidth / 2)
                return <path key={name} fill={fill} d={`M ${x} ${top + h} V ${top + r} Q ${x} ${top} ${x + r} ${top} H ${x + barWidth - r} Q ${x + barWidth} ${top} ${x + barWidth} ${top + r} V ${top + h} Z`} />
              })}
              <rect x={axis + i * step} y={bottom - height} width={step} height={height} fill="transparent" />
              {(i === 0 || i === 14 || i === columns.length - 1) &&
                <text x={center(i)} y={bottom + 16} textAnchor="middle">{formatDate(date, { day: 'numeric', month: 'short' })}</text>}
            </g>
          })}
        </svg>
        {tip && <div className="usage-stack-tip" role="tooltip" style={tipX > 50 ? { right: `${100 - tipX}%` } : { left: `${tipX}%` }}>
          <strong>{formatDate(tip.date)}</strong>
          {tip.segments.map(({ name, value }) => <div key={name}>{name}: {formatCount(value)}</div>)}
          <div>Total: {formatCount(tip.total)}</div>
        </div>}
      </div>
    </div>
    <ul className="usage-stack-legend">
      {accounts.map(({ Name }) => <li key={Name}>
        <span className="usage-dot" aria-hidden="true" style={{ background: accountColor(Name, accounts) }} />{Name}
      </li>)}
    </ul>
  </>
}
