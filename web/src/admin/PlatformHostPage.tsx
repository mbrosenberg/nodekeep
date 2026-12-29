import type { ReactNode } from 'react'
import type { CertificateStatus } from '../api/client'
import { Icon, type IconName } from '../components/Icon'
import { Bar, Dot, Empty, ErrorLine, Headline, Message, Notice, Pill } from '../components/ui'
import { count, dayOnly, gb, mib, percent, uptime } from '../lib/format'
import { useLive } from '../lib/live'
import { certificateState, usePosture } from '../lib/maintenance'
import { useStepUpFailed } from '../lib/stepUp'
import { useStaleSince } from '../lib/useStaleSince'
import { BaselineCard } from './BaselineCard'
import { HostUpdatesCard } from './HostUpdates'
import { Page } from './Page'

interface MetricProps {
  icon: IconName
  title: string
  value: string
  unit: string
  percent: number
  children: ReactNode
}

function Metric({ icon, title, value, unit, percent: share, children }: MetricProps) {
  return (
    <section aria-label={title} className="min-w-0 rounded-xl border border-line bg-surface px-4 pt-3.5 pb-4">
      <div className="flex items-center gap-2 text-[12.5px] font-medium text-muted">
        <Icon name={icon} className="size-[14px] text-faint" />
        <h2>{title}</h2>
      </div>
      {/* On a narrow screen, the unit takes a line of its own instead of leaving the card. */}
      <p className="mt-3 mb-3 flex flex-wrap items-baseline gap-x-1.5 text-[24px] leading-7 font-semibold tracking-[-0.03em]">
        <span className="whitespace-nowrap">{value}</span>
        <small className="text-[13px] font-medium tracking-normal whitespace-nowrap text-muted">{unit}</small>
      </p>
      <Bar percent={share} label={`${title} in use`} />
      <p className="mt-2 truncate text-[11.5px] text-faint">{children}</p>
    </section>
  )
}

function remaining(days: number): string {
  if (days < 0) return 'No longer valid'
  return days === 0 ? 'Less than a day left' : `${count(days, 'day')} left`
}

/** The certificate of the reverse proxy, and how long it is still valid. */
function CertificateCard({ certificate, error }: { certificate?: CertificateStatus; error?: string }) {
  const state = certificate && certificateState(certificate)
  return (
    <section aria-label="TLS certificate" className="min-w-0 rounded-xl border border-line bg-surface p-4 lg:p-6">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        <h2 className="text-[13px] font-semibold">TLS certificate</h2>
        {certificate?.issuer && <span className="text-[13px] text-muted">{certificate.issuer}</span>}
        {state && state.tone !== 'ok' && (
          <span className="ml-auto">
            <Pill tone={state.tone}>{state.label}</Pill>
          </span>
        )}
      </div>
      {error && !certificate && <ErrorLine>{error}</ErrorLine>}
      {!certificate && !error && <Empty>Loading the certificate…</Empty>}
      {certificate?.status === 'not_configured' && (
        <p className="mt-4 text-[13px] text-muted">
          Start nodekeep-agent with <code className="font-mono text-ink">--certificate-file</code> to watch when the certificate of your reverse proxy expires.
        </p>
      )}
      {certificate?.message && (
        <div className="mt-3 overflow-hidden rounded-lg border border-amber/30">
          <Message>{certificate.message}</Message>
        </div>
      )}
      {certificate?.expires_at && state && (
        <>
          <Headline tone={state.tone}>{certificate.days_remaining !== null ? remaining(certificate.days_remaining) : state.label}</Headline>
          <p className="mt-1 text-[12.5px] text-faint">
            Expires <time dateTime={certificate.expires_at}>{dayOnly(certificate.expires_at)}</time>
          </p>
          <p className="mt-3 font-mono text-[12.5px] text-muted [overflow-wrap:anywhere]">
            {(certificate.dns_names.length > 0 ? certificate.dns_names : [certificate.subject]).join(', ')}
          </p>
        </>
      )}
    </section>
  )
}

/** The machine itself: its resources, its operating system and the updates of it, its certificate, and its baseline. */
export function PlatformHostPage() {
  const { host: received, hostError } = useLive()
  const host = received?.value
  const stale = useStaleSince() !== null
  const posture = usePosture()
  const [failed, forgetFailure] = useStepUpFailed()
  const swapShare = host ? percent(host.swap.used_bytes, host.swap.total_bytes) : 0
  return (
    <Page
      title="Host"
      meta={
        host && (
          <>
            <span className="inline-flex h-6 max-w-full items-center gap-2 rounded-full border border-line bg-raised/60 px-2.5 font-mono text-[12px] text-slate-200">
              <Dot tone={stale ? 'warn' : 'ok'} />
              <span className="truncate">{host.hostname}</span>
            </span>
            <span className="text-[12.5px] text-faint">
              {host.os} · kernel <span className="font-mono text-[0.94em]">{host.kernel}</span> · {host.arch} · up {uptime(host.uptime_seconds)}
            </span>
          </>
        )
      }
    >
      {failed && <Notice tone="fail">Your identity was not confirmed, so nothing was changed on the host.</Notice>}
      {hostError && <Notice tone="fail">{hostError}</Notice>}
      {!host && !hostError && <Empty>Loading host status…</Empty>}
      {host && (
        <div className="mb-4 grid grid-cols-2 gap-2.5 lg:gap-4 xl:grid-cols-4">
          <Metric icon="cpu" title="CPU" value={host.cpu_percent.toFixed(0)} unit="%" percent={host.cpu_percent}>
            {count(host.cpu_count, 'core')} · load {host.load_average.map((load) => load.toFixed(2)).join(' · ')}
          </Metric>
          <Metric
            icon="memory"
            title="Memory"
            value={mib(host.memory.used_bytes)}
            unit={`/ ${mib(host.memory.total_bytes)} MiB`}
            percent={percent(host.memory.used_bytes, host.memory.total_bytes)}
          >
            {mib(host.memory.available_bytes)} MiB available
          </Metric>
          <Metric
            icon="disk"
            title="Disk"
            value={gb(host.root_disk.used_bytes)}
            unit={`/ ${gb(host.root_disk.total_bytes)} GB`}
            percent={percent(host.root_disk.used_bytes, host.root_disk.total_bytes)}
          >
            {gb(host.root_disk.available_bytes)} GB available on the root file system
          </Metric>
          <Metric icon="swap" title={host.swap.zram ? 'zram swap' : 'Swap'} value={mib(host.swap.used_bytes)} unit={`/ ${mib(host.swap.total_bytes)} MiB`} percent={swapShare}>
            {host.swap.total_bytes === 0 ? 'No swap is configured' : host.swap.zram ? 'Compressed memory' : 'On disk'}
          </Metric>
        </div>
      )}
      <div className="grid items-stretch gap-4 xl:grid-cols-[minmax(0,1.22fr)_minmax(0,1fr)]">
        <HostUpdatesCard onApply={forgetFailure} />
        <CertificateCard certificate={posture.data?.certificate} error={posture.error} />
      </div>
      <div className="mt-4">
        <BaselineCard onApply={forgetFailure} />
      </div>
    </Page>
  )
}
