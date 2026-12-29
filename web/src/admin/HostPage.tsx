import type { ReactNode } from 'react'
import { Icon, type IconName } from '../components/Icon'
import { Link } from '../components/Link'
import { Bar, Empty, Notice } from '../components/ui'
import { gb, mib, percent, uptime } from '../lib/format'
import { useLive } from '../lib/live'
import { useStepUpFailed } from '../lib/stepUp'
import { BaselineCard } from './BaselineCard'
import { AuditCard, RunsCard } from './history'
import { PageHeader } from './PageHeader'

interface MetricProps {
  icon: IconName
  title: string
  note: string
  value: string
  unit: string
  percent: number
  children: ReactNode
}

function Metric({ icon, title, note, value, unit, percent: share, children }: MetricProps) {
  return (
    <section aria-label={title} className="min-w-0 rounded-[14px] border border-line bg-surface px-4 pt-3 pb-3.5">
      <div className="flex items-center gap-2 text-[12.5px] font-semibold text-muted">
        <Icon name={icon} className="size-4 text-faint" />
        <h2>{title}</h2>
        <span className="ml-auto truncate text-[11.5px] font-medium">{note}</span>
      </div>
      <p className="mt-3 mb-2.5 text-[23px] leading-none font-bold tracking-[-0.03em] whitespace-nowrap">
        {value}
        <small className="text-[12.5px] font-semibold tracking-normal text-muted"> {unit}</small>
      </p>
      <Bar percent={share} label={`${title} in use`} />
      <p className="mt-2 truncate text-[11.5px] text-faint">{children}</p>
    </section>
  )
}

export function HostPage({ query }: { query: string }) {
  const { host: received, hostError } = useLive()
  const host = received?.value
  const [failed, forgetFailure] = useStepUpFailed()
  const swapShare = host ? percent(host.swap.used_bytes, host.swap.total_bytes) : 0
  return (
    <>
      <PageHeader title="Host">
        {host ? (
          <>
            <span className="font-mono text-[0.92em]">{host.hostname}</span> · {host.os} · kernel{' '}
            <span className="font-mono text-[0.92em]">{host.kernel}</span> · {host.arch} · up {uptime(host.uptime_seconds)}
          </>
        ) : (
          'Resources and recent activity'
        )}
      </PageHeader>
      {failed && <Notice tone="fail">Your identity was not confirmed, so the baseline was not applied.</Notice>}
      {hostError && <Notice tone="fail">{hostError}</Notice>}
      {!host && !hostError && <Empty>Loading host status…</Empty>}
      {host && (
        <div className="mb-4 grid gap-2.5 sm:grid-cols-2 lg:gap-4 xl:grid-cols-4">
          <Metric
            icon="cpu"
            title="CPU"
            note={host.cpu_count === 1 ? '1 core' : `${host.cpu_count} cores`}
            value={host.cpu_percent.toFixed(0)}
            unit="%"
            percent={host.cpu_percent}
          >
            Load {host.load_average.map((load) => load.toFixed(2)).join(' · ')}
          </Metric>
          <Metric
            icon="memory"
            title="Memory"
            note={`${percent(host.memory.used_bytes, host.memory.total_bytes).toFixed(0)}%`}
            value={mib(host.memory.used_bytes)}
            unit={`/ ${mib(host.memory.total_bytes)} MiB`}
            percent={percent(host.memory.used_bytes, host.memory.total_bytes)}
          >
            {mib(host.memory.available_bytes)} MiB available
          </Metric>
          <Metric
            icon="disk"
            title="Disk"
            note="Root filesystem"
            value={gb(host.root_disk.used_bytes)}
            unit={`/ ${gb(host.root_disk.total_bytes)} GB`}
            percent={percent(host.root_disk.used_bytes, host.root_disk.total_bytes)}
          >
            {gb(host.root_disk.available_bytes)} GB available
          </Metric>
          <Metric
            icon="swap"
            title={host.swap.zram ? 'zram swap' : 'Swap'}
            note={host.swap.total_bytes > 0 ? `${swapShare.toFixed(0)}%` : 'None'}
            value={mib(host.swap.used_bytes)}
            unit={`/ ${mib(host.swap.total_bytes)} MiB`}
            percent={swapShare}
          >
            {host.swap.total_bytes === 0 ? 'No swap is configured' : host.swap.zram ? 'Compressed memory' : 'On disk'}
          </Metric>
        </div>
      )}
      <div className="grid items-start gap-4 xl:grid-cols-2">
        <div className="min-w-0 xl:col-span-2">
          <BaselineCard query={query} onApply={forgetFailure} />
        </div>
        <RunsCard limit={6} query={query} />
        <AuditCard limit={6} query={query} />
      </div>
      <p className="mt-4 text-[13px]">
        <Link href="/admin/activity" className="font-semibold text-mint hover:underline">
          View all activity
        </Link>
      </p>
    </>
  )
}
