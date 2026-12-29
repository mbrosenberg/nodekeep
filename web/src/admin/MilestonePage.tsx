import { Icon } from '../components/Icon'
import { Pill } from '../components/ui'
import type { Area } from './areas'
import { PageHeader } from './PageHeader'
import { PlannedItems, type PlannedItem } from './PlannedItems'

interface Plan {
  summary: string
  items: PlannedItem[]
}

// Matches the roadmap in docs/architecture/overview.md.
const plans: Record<string, Plan> = {
  '/admin/security': {
    summary: 'Secrets, sensitive operations, and the patch state of this server.',
    items: [
      { title: 'Secrets', detail: 'Values stay in OpenBao. Nodekeep shows where they are used.', milestone: 'M3' },
      { title: 'Step-up', detail: 'Sensitive operations ask for a passkey again.', milestone: 'M3' },
      { title: 'Vulnerabilities', detail: 'Trivy checks images and the host.', milestone: 'M4' },
    ],
  },
  '/admin/automation': {
    summary: 'Recurring work that keeps this server healthy.',
    items: [
      { title: 'Backups', detail: 'Snapshots with restic, on a schedule you choose.', milestone: 'M4' },
      { title: 'Restore tests', detail: 'Regular proof that a backup can be restored.', milestone: 'M4' },
      { title: 'Updates', detail: 'Pending updates of applications and the host.', milestone: 'M4' },
    ],
  },
}

export function MilestonePage({ area }: { area: Area }) {
  const plan = plans[area.path]
  if (!plan) return null
  return (
    <>
      <PageHeader title={area.name} actions={<Pill tone="muted">Not available yet</Pill>}>
        {plan.summary}
      </PageHeader>
      <div className="rounded-[14px] border border-dashed border-line-strong bg-surface p-4 lg:p-6">
        <div className="mb-4 flex items-center gap-3">
          <span className="grid size-[42px] shrink-0 place-items-center rounded-xl bg-muted/13 text-slate-300">
            <Icon name={area.icon} className="size-[22px]" />
          </span>
          <p className="text-[13px] text-muted">
            Nodekeep does not check or manage any of this yet. This page shows what is planned, not the state of your server.
          </p>
        </div>
        <PlannedItems items={plan.items} />
      </div>
    </>
  )
}
