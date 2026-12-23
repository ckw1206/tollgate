import { useEffect, useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { Area, AreaChart, CartesianGrid, Line, LineChart, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import { dash, fmtTokens, short, usd, when } from '../api'
import { useAuth } from '../auth'
import { niceTicks, tickLabel, usdTickLabel } from '../chartTicks'
import GetStarted from '../components/GetStarted'
import { Badge, Banner, controlCls, DetailPanel, ErrorText, PageHeader, Segmented, Skeleton, Sparkline, Table, useLoad } from '../components/ui'
import { beforeRetention, fmtBucket, isDay, PER_WORD, RANGES, spanOf } from '../range'
import type { Granularity, Range } from '../range'
import type { ApiKey, Group, SpendLog, SpendRow, User } from '../types'

type Spend = { rows: SpendRow[] }
type Metric = 'tokens' | 'requests' | 'cost'
type View = 'bars' | 'trend'

const fmt = new Intl.NumberFormat()
const METRICS: { value: Metric; label: string }[] = [{ value: 'tokens', label: 'Tokens' }, { value: 'requests', label: 'Requests' }, { value: 'cost', label: 'Cost' }]
const VIEWS: { value: View; label: string }[] = [{ value: 'trend', label: 'Trend' }, { value: 'bars', label: 'Bars' }]
const METRIC_NOUN: Record<Metric, string> = { tokens: 'tokens', requests: 'requests', cost: 'spend' }
// What the boards open with: the per-model trend, everything ranked by tokens.
const DEFAULT_VIEW: View = 'trend'
const DEFAULT_METRIC: Metric = 'tokens'
const SHOW = [10, 25, 50, 100]
const SHOW_KEY = 'tollgate.recent'
// Recent requests' text filters: server-side substring matches (owner gated like its column).
type ReqFilters = { owner: string; key: string; model: string }
const REQ_FILTERS: { name: keyof ReqFilters; label: string; perm?: string }[] = [
  { name: 'owner', label: 'Owner', perm: 'spend:read_all' },
  { name: 'key', label: 'API key' },
  { name: 'model', label: 'Model' },
]

const ZERO_ROW: SpendRow = { bucket: '', requests: 0, input_tokens: 0, output_tokens: 0, cost_nanos: 0 }

const metricOf = (r: SpendRow, m: Metric) => (m === 'cost' ? r.cost_nanos : m === 'requests' ? r.requests : r.input_tokens + r.output_tokens)
const showMetric = (v: number, m: Metric) => (m === 'cost' ? usd(v) : m === 'tokens' ? fmtTokens(v) : fmt.format(v))
const pct = (v: number, total: number) => `${total ? ((v / total) * 100).toFixed(1) : '0.0'}%`

// yAxis: explicit 1/2/5 ticks from 0 to the busiest bucket, labels exact to the tick step
// (../chartTicks.ts). Money stays integer nano-USD in the data; dollars are for display only.
// An all-zero cost series (free models) still gets a $0–$0.01 scale.
function yAxis(max: number, metric: Metric) {
  const { ticks, step } = niceTicks(max > 0 ? max : metric === 'cost' ? 10_000_000 : 4)
  const fmtTick = (v: number) => (metric === 'cost' ? usdTickLabel(v, step) : tickLabel(v, step))
  const width = Math.max(40, Math.max(...ticks.map((t) => fmtTick(t).length)) * 7 + 12)
  return { ticks, domain: [0, ticks[ticks.length - 1]!] as [number, number], tickFormatter: (v: unknown) => fmtTick(Number(v)), width }
}

// Shared Recharts styling, all from theme tokens.
const axisTick = { fill: 'var(--muted-foreground)', fontSize: 11 }
const tooltipProps = {
  contentStyle: { background: 'var(--popover)', border: '1px solid var(--border)', borderRadius: 'var(--radius-md)', color: 'var(--foreground)', fontSize: 12, padding: '8px 10px' },
  labelStyle: { color: 'var(--muted-foreground)', marginBottom: 4 },
  itemStyle: { padding: 0 },
  cursor: { stroke: 'var(--border)' },
}

const storedShow = () => {
  try {
    const n = Number(localStorage.getItem(SHOW_KEY))
    return SHOW.includes(n) ? n : 10
  } catch {
    return 10
  }
}

// isDay, day labels, and the span model (range → window + granularity + bucket labels) live in
// ../range.ts; the buckets must match the SQL labels in core/db/repo/spend.go exactly (tested).

// DayInput: a custom-range date field. Typing a year passes through 0002, 0020 and 0202, so the
// field keeps its own draft and only whole days from 2000 on reach the URL; blur drops a bad draft.
function DayInput({ label, value, min, max, onCommit }: { label: string; value: string; min?: string; max?: string; onCommit: (d: string) => void }) {
  const [draft, setDraft] = useState(value)
  useEffect(() => setDraft(value), [value])
  return (
    <input
      type="date"
      aria-label={label}
      className={controlCls + ' h-9 text-sm'}
      value={draft}
      min={min}
      max={max}
      onBlur={() => setDraft(value)}
      onChange={(e) => {
        setDraft(e.target.value)
        if (isDay(e.target.value)) onCommit(e.target.value)
      }}
    />
  )
}

// Stat: signage label with a 30-day sparkline (always the last 30 days by day, whatever the
// range; primary tone for spend, muted otherwise), the range value, and a one-line breakdown.
function Stat({ label, value, sub, spark, tone, title }: { label: string; value: string | null; sub?: ReactNode; spark?: number[] | null; tone?: 'primary' | 'muted'; title?: string }) {
  return (
    <div className="flex min-w-0 flex-col gap-1 rounded-lg border border-border bg-card p-4">
      <div className="flex items-start justify-between gap-3">
        <div className="font-mono text-[11px] uppercase tracking-[0.06em] text-muted-foreground">{label}</div>
        {spark && spark.length > 1 && (
          <span className="shrink-0" title="Last 30 days, by day">
            <Sparkline points={spark} tone={tone ?? 'muted'} />
          </span>
        )}
      </div>
      <div className="text-2xl font-semibold leading-tight tabular-nums break-words lg:text-3xl" title={title}>{value ?? <Skeleton className="my-1.5 h-7 w-28" />}</div>
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 text-xs text-muted-foreground tabular-nums">
        <span className="min-h-4">{value === null ? <Skeleton className="h-3 w-32" /> : sub}</span>
        {spark && spark.length > 1 && <span className="text-[10px]">30-day trend</span>}
      </div>
    </div>
  )
}

// Panel: a card with a title, an optional one-line description and optional controls. Controls
// drop under the title on narrow screens instead of squeezing it.
function Panel({ title, subtitle, actions, footer, children }: { title: string; subtitle?: ReactNode; actions?: ReactNode; footer?: ReactNode; children: ReactNode }) {
  return (
    <section className="flex min-w-0 flex-col rounded-lg border border-border bg-card p-4 sm:p-5">
      <div className="mb-4 flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
        <div className="min-w-0">
          <h2 className="text-sm font-semibold">{title}</h2>
          {subtitle && <p className="mt-0.5 text-xs text-muted-foreground">{subtitle}</p>}
        </div>
        {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
      </div>
      <div className="min-w-0 flex-1">{children}</div>
      {footer && <p className="mt-3 text-xs text-muted-foreground">{footer}</p>}
    </section>
  )
}

function Empty({ children, className = 'py-10' }: { children: ReactNode; className?: string }) {
  return <p className={`flex items-center justify-center text-center text-sm text-muted-foreground ${className}`}>{children}</p>
}

const ListSkeleton = () => <div className="space-y-4 py-1">{[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-4 w-full" />)}</div>

// RankList: up to 8 rows, bar = share of the leader, % = share of the total. Shared by Top
// models (Bars view) and the Top users / Top groups boards.
function RankList({ rows, metric, label }: { rows: SpendRow[]; metric: Metric; label: (r: SpendRow) => { text: string; title?: string } }) {
  const total = rows.reduce((s, r) => s + metricOf(r, metric), 0)
  const leader = rows.length ? metricOf(rows[0]!, metric) : 0
  return (
    <ol className="flex flex-col">
      {rows.slice(0, 8).map((r, i) => {
        const v = metricOf(r, metric)
        const l = label(r)
        return (
          <li key={r.bucket} className="grid grid-cols-[20px_minmax(0,1fr)_auto] items-center gap-3 border-b border-border py-2 last:border-b-0">
            <code className="font-mono text-xs text-muted-foreground">{i + 1}</code>
            <div className="flex min-w-0 flex-col gap-1.5">
              <div className="flex items-baseline justify-between gap-2 text-[13px]">
                <span className="truncate font-medium" title={l.title ?? l.text}>{l.text}</span>
                <span className="whitespace-nowrap text-xs text-muted-foreground tabular-nums">{pct(v, total)}</span>
              </div>
              <div className="h-1 bg-muted">
                <div className="h-1 bg-primary" style={{ width: `${leader ? Math.max((v / leader) * 100, v ? 2 : 0) : 0}%` }} />
              </div>
            </div>
            <span className="min-w-[72px] text-right text-[13px] tabular-nums" title={metric === 'cost' ? undefined : fmt.format(v)}>{showMetric(v, metric)}</span>
          </li>
        )
      })}
    </ol>
  )
}

// UsageChart: the range's spend per bucket (missing buckets are 0), $ ticks and tooltip.
function UsageChart({ rows, buckets, granularity, empty }: { rows: SpendRow[] | null; buckets: string[]; granularity: Granularity; empty: string }) {
  if (rows === null) return <Skeleton className="h-[260px] w-full" />
  if (rows.length === 0) return <Empty className="h-[140px] rounded-md border border-dashed border-border">{empty}</Empty>
  const byBucket = new Map(rows.map((r) => [r.bucket, r.cost_nanos]))
  const data = buckets.map((b) => ({ bucket: b, cost: byBucket.get(b) ?? 0 }))
  const y = yAxis(Math.max(0, ...data.map((p) => p.cost)), 'cost')
  return (
    <div className="h-[260px]">
      <ResponsiveContainer width="100%" height="100%">
        <AreaChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
          <CartesianGrid vertical={false} stroke="var(--border)" strokeDasharray="3 3" />
          <XAxis dataKey="bucket" tick={axisTick} tickLine={false} axisLine={{ stroke: 'var(--border)' }} tickFormatter={(b) => fmtBucket(String(b), granularity)} minTickGap={28} interval="preserveStartEnd" tickMargin={6} />
          <YAxis tick={axisTick} tickLine={false} axisLine={false} {...y} />
          <Tooltip {...tooltipProps} formatter={(v) => [usd(Number(v ?? 0)), 'Spend']} labelFormatter={(b) => fmtBucket(String(b), granularity)} />
          {/* A single-bucket range (e.g. a one-day custom) is one point: give it a dot. */}
          <Area type="monotone" name="Spend" dataKey="cost" stroke="var(--primary)" fill="var(--primary)" fillOpacity={0.12} strokeWidth={2} dot={data.length === 1 ? { r: 3, fill: 'var(--primary)' } : false} />
        </AreaChart>
      </ResponsiveContainer>
    </div>
  )
}

// TopModels: Trend = the top 5 as per-bucket lines from group_by=model,<granularity>, fetched
// only when shown. Bars = up to 8 models from group_by=model. Opens on Trend ranked by tokens.
// Scope (admins): one dropdown, Everyone or one user — user_id is appended to this panel's
// fetches only; the stat cards and the spend chart stay global.
function TopModels({ rows, emptyText, span, granularity, can, users }: { rows: SpendRow[] | null; emptyText: string; span: ReturnType<typeof spanOf>; granularity: Granularity; can: boolean; users: User[] | null }) {
  const [view, setView] = useState<View>(DEFAULT_VIEW)
  const [metric, setMetric] = useState<Metric>(DEFAULT_METRIC)
  const [userId, setUserId] = useState('') // '' = everyone
  // A user removed from the org while picked: fall back to everyone.
  const scoped = userId !== '' && (users ?? []).some((u) => u.id === userId)
  const extra = scoped ? `&user_id=${userId}` : ''
  const trend = useLoad<Spend>(view === 'trend' ? `/console/api/v1/spend?group_by=${span.modelGroupBy}&${span.q}${extra}` : null)
  // Scoped, the bars (and the trend's top 5) rank that user's models, not the global rows.
  const own = useLoad<Spend>(scoped ? `/console/api/v1/spend?group_by=model&${span.q}${extra}` : null)
  const shown = scoped ? (own.data?.rows ?? (own.error ? [] : null)) : rows
  // Free models that served requests stay listed (at $0.00) under Cost.
  const sorted = useMemo(() => (shown ?? []).filter((r) => r.requests > 0).sort((a, b) => metricOf(b, metric) - metricOf(a, metric)), [shown, metric])
  const total = sorted.reduce((s, r) => s + metricOf(r, metric), 0)
  const scopeName = scoped ? (users ?? []).find((u) => u.id === userId)?.email : null
  return (
    <Panel
      title="Top models"
      subtitle={
        view === 'trend'
          ? `${PER_WORD[granularity][0]!.toUpperCase()}${PER_WORD[granularity].slice(1)} ${METRIC_NOUN[metric]} of the top 5 models${scopeName ? ` · ${scopeName}` : ''}`
          : `Ranked by ${METRIC_NOUN[metric]} · ${span.label}${scopeName ? ` · ${scopeName}` : ''}`
      }
      actions={
        <>
          <Segmented label="View" value={view} onChange={setView} options={VIEWS} />
          <Segmented label="Rank by" value={metric} onChange={setMetric} options={METRICS} />
          {/* One always-present, fixed-width control: picking a user never reflows the header. */}
          {can && (
            <select aria-label="Top models scope" className={controlCls + ' h-7 w-44 bg-background text-xs'} value={scoped ? userId : ''} onChange={(e) => setUserId(e.target.value)}>
              <option value="">Everyone</option>
              {(users ?? []).map((u) => (
                <option key={u.id} value={u.id}>{u.email}</option>
              ))}
            </select>
          )}
        </>
      }
      footer={view === 'bars' && sorted.length > 0 ? 'Bar = share of the top model · % = share of the total' : undefined}
    >
      {scoped && <ErrorText>{own.error}</ErrorText>}
      {shown === null ? (
        view === 'trend' ? <Skeleton className="h-[240px] w-full" /> : <ListSkeleton />
      ) : sorted.length === 0 ? (
        <Empty className={view === 'trend' ? 'h-[140px] rounded-md border border-dashed border-border' : 'py-10'}>{emptyText}</Empty>
      ) : view === 'trend' ? (
        <>
          <ErrorText>{trend.error}</ErrorText>
          <Trend top={sorted.slice(0, 5)} total={total} metric={metric} rows={trend.data?.rows ?? (trend.error ? [] : null)} buckets={span.buckets} granularity={granularity} />
        </>
      ) : (
        <RankList rows={sorted} metric={metric} label={(r) => ({ text: r.bucket })} />
      )}
    </Panel>
  )
}

type Point = { bucket: string; v: number[] }

// Trend: one line per model over every bucket of the range (missing buckets are 0) with real
// axes and a tooltip naming each model, then a legend table: colour, model, share, range total.
function Trend({ top, total, metric, rows, buckets, granularity }: { top: SpendRow[]; total: number; metric: Metric; rows: SpendRow[] | null; buckets: string[]; granularity: Granularity }) {
  if (rows === null) return <Skeleton className="h-[240px] w-full" />
  const at = new Map(rows.map((r) => [`${r.bucket}\n${r.day}`, metricOf(r, metric)]))
  const data: Point[] = buckets.map((b) => ({ bucket: b, v: top.map((m) => at.get(`${m.bucket}\n${b}`) ?? 0) }))
  const y = yAxis(Math.max(0, ...data.flatMap((p) => p.v)), metric)
  return (
    <div className="flex flex-col gap-4">
      <div className="h-[240px]">
        <ResponsiveContainer width="100%" height="100%">
          <LineChart data={data} margin={{ top: 8, right: 8, bottom: 0, left: 0 }}>
            <CartesianGrid vertical={false} stroke="var(--border)" strokeDasharray="3 3" />
            <XAxis dataKey="bucket" tick={axisTick} tickLine={false} axisLine={{ stroke: 'var(--border)' }} tickFormatter={(b) => fmtBucket(String(b), granularity)} minTickGap={28} interval="preserveStartEnd" tickMargin={6} />
            <YAxis tick={axisTick} tickLine={false} axisLine={false} {...y} />
            <Tooltip {...tooltipProps} formatter={(v) => showMetric(Number(v ?? 0), metric)} labelFormatter={(b) => fmtBucket(String(b), granularity)} itemSorter={(i) => -Number(i.value ?? 0)} />
            {top.map((m, i) => (
              <Line
                key={m.bucket}
                type="monotone"
                name={m.bucket}
                dataKey={(p: Point) => p.v[i]}
                stroke={`var(--chart-${i + 1})`}
                strokeWidth={2}
                dot={buckets.length === 1 ? { r: 3, fill: `var(--chart-${i + 1})` } : false}
              />
            ))}
          </LineChart>
        </ResponsiveContainer>
      </div>
      <table className="w-full table-fixed text-[13px]">
        <thead>
          <tr className="border-b border-border text-left text-xs text-muted-foreground">
            <th className="w-5 pb-1.5 font-normal"><span className="sr-only">Colour</span></th>
            <th className="pb-1.5 font-normal">Model</th>
            <th className="w-16 pb-1.5 text-right font-normal">Share</th>
            <th className="w-24 pb-1.5 text-right font-normal">Range total</th>
          </tr>
        </thead>
        <tbody>
          {top.map((m, i) => {
            const v = metricOf(m, metric)
            return (
              <tr key={m.bucket} className="border-b border-border last:border-b-0">
                <td className="py-1.5"><span className="block h-2.5 w-2.5" style={{ background: `var(--chart-${i + 1})` }} /></td>
                <td className="truncate py-1.5 font-medium" title={m.bucket}>{m.bucket}</td>
                <td className="py-1.5 text-right text-xs text-muted-foreground tabular-nums">{pct(v, total)}</td>
                <td className="py-1.5 text-right tabular-nums" title={metric === 'cost' ? undefined : fmt.format(v)}>{showMetric(v, metric)}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

// TopBoard: the Top users / Top groups board (admins). Same bar semantics as Top models' Bars,
// with its own "Rank by" (opens on Tokens). Rows are group_by=user|group; ids resolve to an
// email/group name from the /users and /groups lists (short(id) while those load or for an id
// that no longer exists).
function TopBoard({ title, rows, emptyText, names, rangeLabel }: { title: string; rows: SpendRow[] | null; emptyText: string; names: Map<string, string> | null; rangeLabel: string }) {
  const [metric, setMetric] = useState<Metric>(DEFAULT_METRIC)
  const sorted = useMemo(() => (rows ?? []).filter((r) => r.requests > 0).sort((a, b) => metricOf(b, metric) - metricOf(a, metric)), [rows, metric])
  return (
    <Panel
      title={title}
      subtitle={`Ranked by ${METRIC_NOUN[metric]} · ${rangeLabel}`}
      actions={<Segmented label={`${title}: rank by`} value={metric} onChange={setMetric} options={METRICS} />}
      footer={sorted.length > 0 ? 'Bar = share of the top entry · % = share of the total' : undefined}
    >
      {rows === null ? (
        <ListSkeleton />
      ) : sorted.length === 0 ? (
        <Empty>{emptyText}</Empty>
      ) : (
        <RankList rows={sorted} metric={metric} label={(r) => ({ text: names?.get(r.bucket) ?? short(r.bucket), title: r.bucket })} />
      )}
    </Panel>
  )
}

export default function Dashboard() {
  const { me, can } = useAuth()
  const [params, setParams] = useSearchParams()
  // ?welcome=1 comes from first-run setup: show the banner once, then drop the flag.
  const [welcome, setWelcome] = useState(() => params.get('welcome') === '1')
  useEffect(() => {
    if (params.has('welcome')) {
      const p = new URLSearchParams(params)
      p.delete('welcome')
      setParams(p, { replace: true })
    }
  }, [params, setParams])

  // The range lives in the URL (?range=90d; custom adds from/to days) and drives every panel.
  const tz = me?.server.timezone || 'UTC'
  const rawRange = params.get('range')
  const range: Range = RANGES.find((r) => r.value === rawRange)?.value ?? '30d'
  const pFrom = params.get('from')
  const pTo = params.get('to')
  const span = useMemo(() => spanOf(range, pFrom, pTo, tz), [range, pFrom, pTo, tz])
  const setRange = (patch: Record<string, string | null>) => {
    const p = new URLSearchParams(params)
    for (const [k, v] of Object.entries(patch)) {
      if (v === null) p.delete(k)
      else p.set(k, v)
    }
    setParams(p, { replace: true })
  }
  const pickRange = (r: Range) =>
    setRange(r === 'custom' ? { range: r, from: span.fromDay, to: span.toDay } : { range: r, from: null, to: null })

  const [show, setShow] = useState(storedShow)
  const daily = useLoad<Spend>(`/console/api/v1/spend?group_by=${span.groupBy}&${span.q}`)
  const byModel = useLoad<Spend>(`/console/api/v1/spend?group_by=model&${span.q}`)
  // Recent requests has its own range ('' = the page's) and text filters, applied after a pause in typing.
  const [reqRange, setReqRange] = useState<Range | ''>('')
  const [reqFilters, setReqFilters] = useState<ReqFilters>({ owner: '', key: '', model: '' })
  const [applied, setApplied] = useState(reqFilters)
  useEffect(() => {
    const t = setTimeout(() => setApplied(reqFilters), 300)
    return () => clearTimeout(t)
  }, [reqFilters])
  const reqSpan = useMemo(() => (reqRange ? spanOf(reqRange, null, null, tz) : span), [reqRange, span, tz])
  const reqQ = new URLSearchParams(Object.entries(applied).filter(([, v]) => v.trim()).map(([k, v]) => [k, v.trim()])).toString()
  const filtered = reqRange !== '' || reqQ !== ''
  const recent = useLoad<SpendLog[]>(`/console/api/v1/spend/requests?${reqSpan.q}&limit=${show}${reqQ ? `&${reqQ}` : ''}`)
  // Older than the per-request logs: the list stops at the retention edge, the totals don't (#26).
  const retentionDays = me?.server.spend_retention_days ?? 0
  const pruned = beforeRetention(reqSpan.q, retentionDays)
  // Stat-card sparklines: always the last 30 days by day, whatever range the
  // panels use — one /spend?group_by=day fetch feeds all three series.
  const spark30 = useMemo(() => spanOf('30d', null, null, tz), [tz])
  const spark = useLoad<Spend>(`/console/api/v1/spend?group_by=day&${spark30.q}`)

  // Admin-only: the Top users / Top groups boards and the Top models scope toggle. The users
  // list serves both the boards' name resolution and the toggle's dropdown (contract C5/C6).
  const admin = can('spend:read_all')
  const byUser = useLoad<Spend>(admin ? `/console/api/v1/spend?group_by=user&${span.q}` : null)
  const byGroup = useLoad<Spend>(admin ? `/console/api/v1/spend?group_by=group&${span.q}` : null)
  const users = useLoad<User[]>(admin ? '/console/api/v1/users' : null)
  const groups = useLoad<Group[]>(admin ? '/console/api/v1/groups' : null)
  const userNames = useMemo(() => (users.data ? new Map(users.data.map((u) => [u.id, u.email])) : null), [users.data])
  const groupNames = useMemo(() => (groups.data ? new Map(groups.data.map((g) => [g.id, g.name])) : null), [groups.data])

  const rows = daily.data?.rows ?? null
  const sum = (f: (r: SpendRow) => number) => (rows ? rows.reduce((s, r) => s + f(r), 0) : null)
  const spend = sum((r) => r.cost_nanos)
  const requests = sum((r) => r.requests)
  const tokens = sum((r) => r.input_tokens + r.output_tokens)
  const tokensIn = sum((r) => r.input_tokens)
  const tokensOut = sum((r) => r.output_tokens)
  // Sparkline series, zero-filled for days without spend.
  const sparkByBucket = new Map((spark.data?.rows ?? []).map((r) => [r.bucket, r]))
  const sparkSeries = (f: (r: SpendRow) => number) => (spark.data ? spark30.buckets.map((b) => f(sparkByBucket.get(b) ?? ZERO_ROW)) : null)

  // Empty dashboard without the checklist (members and viewers): a next step, never a dead end.
  // "Yet" copy only when nothing has ever been recorded; a quiet range says "in this period".
  const ever = useLoad<Spend>(rows !== null && rows.length === 0 ? '/console/api/v1/spend?group_by=model&from=1970-01-01T00%3A00%3A00Z' : null)
  const neverUsed = rows !== null && rows.length === 0 && ever.data !== null && ever.data.rows.length === 0
  // Members and viewers without a key get a next step, never a dead end.
  const myKeys = useLoad<ApiKey[]>(can('models:write') ? null : '/console/api/v1/keys')
  const nothingYet = myKeys.data !== null && myKeys.data.length === 0
  const recentRows = recent.data ?? (recent.error ? [] : null)
  return (
    <>
      {welcome && me && (
        <div className="mb-6">
          <Banner onDismiss={() => setWelcome(false)}>
            <b className="font-semibold">Admin account created.</b> You're signed in as {me.user.email}. The setup token is now invalid.
          </Banner>
        </div>
      )}
      <PageHeader title={can('spend:read_all') ? 'Usage — everyone' : 'Your usage'}>
        {range === 'custom' && (
          <>
            <DayInput label="From" value={span.fromDay} max={span.toDay} onCommit={(d) => setRange({ from: d })} />
            <DayInput label="To" value={span.toDay} min={span.fromDay} onCommit={(d) => setRange({ to: d })} />
          </>
        )}
        <select aria-label="Range" className={controlCls + ' h-9 text-sm'} value={range} onChange={(e) => pickRange(e.target.value as Range)}>
          {RANGES.map((r) => <option key={r.value} value={r.value}>{r.label}</option>)}
        </select>
      </PageHeader>
      {can('models:write') && <GetStarted />}
      {nothingYet && (
        <p className="-mt-2 mb-4 text-sm text-muted-foreground">
          {can('keys:write_own') ? (
            <>
              Create a key on <Link to="/keys" className="text-link-foreground underline underline-offset-2 hover:text-foreground">API keys</Link> to make your first request.
            </>
          ) : (
            'Ask an admin to create an API key for you.'
          )}
        </p>
      )}
      <div className="mb-4">
        <ErrorText>{daily.error || byModel.error || recent.error || spark.error || (admin ? byUser.error || byGroup.error : '')}</ErrorText>
      </div>
      <div className="mb-6 grid grid-cols-1 gap-4 lg:grid-cols-3">
        <Stat
          label="Spend"
          value={spend == null ? null : usd(spend)}
          sub={requests ? `${usd(Math.round(spend! / requests))} avg per request` : span.label}
          spark={sparkSeries((r) => r.cost_nanos)}
          tone="primary"
        />
        <Stat label="Requests" value={requests == null ? null : fmt.format(requests)} sub={span.label} spark={sparkSeries((r) => r.requests)} />
        <Stat
          label="Tokens"
          value={tokens == null ? null : fmtTokens(tokens)}
          sub={tokensIn == null || tokensOut == null ? null : `${fmtTokens(tokensIn)} in · ${fmtTokens(tokensOut)} out`}
          spark={sparkSeries((r) => r.input_tokens + r.output_tokens)}
          title={tokens == null ? undefined : fmt.format(tokens)}
        />
      </div>
      <div className="mb-6 flex flex-col gap-4">
        <Panel title={`Spend per ${span.granularity}`} subtitle={`USD · ${span.label}`}>
          <UsageChart rows={rows} buckets={span.buckets} granularity={span.granularity} empty={neverUsed ? 'No requests yet.' : 'No requests in this period.'} />
        </Panel>
        <TopModels rows={byModel.data?.rows ?? (byModel.error ? [] : null)} emptyText={neverUsed ? 'No models used yet.' : 'No requests in this period.'} span={span} granularity={span.granularity} can={admin} users={users.data} />
      </div>
      {admin && (
        <div className="mb-8 grid grid-cols-1 gap-4 lg:grid-cols-2">
          <TopBoard title="Top users" rows={byUser.data?.rows ?? (byUser.error ? [] : null)} emptyText={neverUsed ? 'No users yet.' : 'No requests in this period.'} names={userNames} rangeLabel={span.label} />
          <TopBoard title="Top groups" rows={byGroup.data?.rows ?? (byGroup.error ? [] : null)} emptyText={neverUsed ? 'No groups yet.' : 'No requests in this period.'} names={groupNames} rangeLabel={span.label} />
        </div>
      )}
      <div className="mb-2 flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-sm font-semibold">Recent requests</h2>
          <p className="mt-0.5 text-xs text-muted-foreground">{reqSpan.label}</p>
        </div>
        <label className="flex items-center gap-2 text-[13px] text-muted-foreground">
          Show
          <select
            aria-label="Rows to show"
            className={controlCls + ' h-8 bg-background text-[13px]'}
            value={show}
            onChange={(e) => {
              const n = Number(e.target.value)
              setShow(n)
              try {
                localStorage.setItem(SHOW_KEY, String(n))
              } catch {
                // storage unavailable (private mode): the choice lasts for this visit
              }
            }}
          >
            {SHOW.map((n) => <option key={n} value={n}>{n}</option>)}
          </select>
        </label>
      </div>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <select aria-label="Recent requests range" className={controlCls + ' h-8 bg-background text-[13px]'} value={reqRange} onChange={(e) => setReqRange(e.target.value as Range | '')}>
          <option value="">Page range</option>
          {RANGES.filter((r) => r.value !== 'custom').map((r) => <option key={r.value} value={r.value}>{r.label}</option>)}
        </select>
        {REQ_FILTERS.filter((f) => !f.perm || can(f.perm)).map((f) => (
          <input
            key={f.name}
            type="search"
            aria-label={`Filter by ${f.label.toLowerCase()}`}
            placeholder={f.label}
            className={controlCls + ' h-8 w-40 bg-background text-[13px]'}
            value={reqFilters[f.name]}
            onChange={(e) => setReqFilters((p) => ({ ...p, [f.name]: e.target.value }))}
          />
        ))}
      </div>
      <Table
        rows={recentRows}
        empty={filtered ? 'No matching requests.' : 'No requests in this period.'}
        rowKey={(l) => String(l.id)}
        rowLabel={(l) => `${l.model_name} at ${when(l.created_at)}`}
        expand={(l) => <DetailPanel items={requestDetail(l)} />}
        cols={[
          { head: 'When', cell: (l) => when(l.created_at) },
          ...(can('spend:read_all') ? [{ head: 'Owner', cell: (l: SpendLog) => dash(l.owner_email) }] : []),
          {
            head: 'API key',
            cell: (l) => (
              playground(l) ? (
                <span className="font-medium">Playground</span>
              ) : (
                <span className="flex flex-col leading-[1.25]">
                  <span className="font-medium">{l.key_alias}</span>
                  <code className="font-mono text-[11px] text-muted-foreground">{l.key_prefix}…</code>
                </span>
              )
            ),
          },
          { head: 'Model', cell: (l) => l.model_name },
          // Input counts cached tokens too, matching the stat cards and the Top models board.
          {
            head: 'Tokens in / out',
            cell: (l) => {
              const tin = l.input_tokens + l.cache_read_tokens + l.cache_write_tokens
              const tout = l.output_tokens
              return (
                <span title={`${fmt.format(tin)} / ${fmt.format(tout)}`}>
                  {fmtTokens(tin)} / {fmtTokens(tout)}
                </span>
              )
            },
          },
          { head: 'Cost', cell: (l) => usd(l.cost_nanos) },
          { head: 'Latency', cell: (l) => `${fmt.format(l.latency_ms)} ms` },
          { head: 'Status', cell: (l) => <StatusBadge l={l} /> },
        ]}
      />
      {!!recentRows?.length && requests !== null && (
        <p className="mt-2 text-xs text-muted-foreground">
          {filtered ? `Latest ${recentRows.length} matching requests ${reqSpan.phrase}` : `Latest ${recentRows.length} of ${fmt.format(requests)} requests ${span.phrase}`} · newest first
        </p>
      )}
      {pruned && (
        <p className="mt-1 text-xs text-muted-foreground">
          Per-request logs are kept for {retentionDays} days, so this list stops there. Totals and charts still include older spend, back to when hourly totals started being kept.
        </p>
      )}
    </>
  )
}

// A client that leaves is a warning, not a gateway or provider failure. A $0 model's request is
// then cancelled upstream and recorded as 499; a priced model's stream drains for billing and, its
// headers already sent, is recorded as http_status 200 with the same "client disconnected" message.
// Any other stream that fails after headers were sent is an error with http_status 200.
const clientLeft = (l: SpendLog) => l.http_status === 499 || l.error_message.startsWith('client disconnected')

function StatusBadge({ l }: { l: SpendLog }) {
  if (l.status === 'success') return <Badge tone="success">ok</Badge>
  const code = l.http_status && l.http_status !== 200 ? l.http_status : null
  if (clientLeft(l)) return <Badge tone="warning">{code ?? 'client left'}</Badge>
  return <Badge tone="error">{code ?? 'error'}</Badge>
}

// created_at is when the request started (latency later it was recorded), to the millisecond here.
function utc(iso: string) {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso || '—' : d.toISOString()
}

// Playground requests carry no key; the API fills in a placeholder alias and prefix.
const playground = (l: SpendLog) => l.source === 'playground'

function requestDetail(l: SpendLog) {
  const n = (v: number) => fmt.format(v)
  return [
    { label: 'Started (server time)', value: when(l.created_at) },
    { label: 'Started (UTC)', value: utc(l.created_at) },
    { label: 'Log ID', value: l.id },
    { label: 'Model', value: l.model_name },
    { label: 'Provider', value: l.provider },
    { label: 'API key', value: playground(l) ? 'None (playground)' : `${l.key_alias} (${l.key_prefix}…)` },
    { label: 'Source', value: l.source },
    { label: 'Input tokens', value: n(l.input_tokens) },
    { label: 'Cache read tokens', value: n(l.cache_read_tokens) },
    { label: 'Cache write tokens', value: n(l.cache_write_tokens) },
    { label: 'Output tokens', value: n(l.output_tokens) },
    { label: 'Cost', value: usd(l.cost_nanos) },
    { label: 'Latency', value: `${n(l.latency_ms)} ms` },
    { label: 'Status', value: `${l.status} · HTTP ${l.http_status}` },
    { label: 'Error', value: l.error_message || '—', wide: true },
  ]
}
