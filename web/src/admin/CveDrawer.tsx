import { useState } from 'react'
import type { Vulnerability } from '../api/client'
import { Drawer } from '../components/Drawer'
import { Button, Empty, FilterButtons, Pill } from '../components/ui'
import { cveSummary, findingState, totalFindings, updatableTag, type ContainerView, type FindingState } from '../lib/inventory'
import { scanLabel, type Scans } from '../lib/scans'
import { ImageState, Scanned, ScanStatus } from './containers'
import { SeverityPill, StatePill, Versions, WaiverNote } from './findings'

type Filter = FindingState | 'all'

const filters: { value: Filter; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'fixable', label: 'Fixable' },
  { value: 'unfixable', label: 'Unfixable' },
  { value: 'waived', label: 'Waived' },
]

function FindingCard({ finding }: { finding: Vulnerability }) {
  return (
    <li aria-label={finding.id} className="flex flex-col gap-2.5 rounded-xl border border-line bg-surface p-3.5">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2">
        <SeverityPill severity={finding.severity} />
        <b className="font-mono text-[13px] font-semibold [overflow-wrap:anywhere]">{finding.id}</b>
        <span className="ml-auto">
          <StatePill finding={finding} />
        </span>
      </div>
      {finding.title && <p className="text-[12.5px] text-muted [overflow-wrap:anywhere]">{finding.title}</p>}
      <p className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <span className="font-mono text-[12.5px] font-medium [overflow-wrap:anywhere]">{finding.package}</span>
        <Versions finding={finding} />
      </p>
      <WaiverNote finding={finding} />
    </li>
  )
}

interface Props {
  view: ContainerView
  scans: Scans
  /** Opens the review of the newer image. */
  onUpdate: () => void
  onClose: () => void
}

/**
 * Every known vulnerability of the image of one container, with what can be
 * done about it: update the image, or scan it again.
 */
export function CveDrawer({ view, scans, onUpdate, onClose }: Props) {
  const { container, image, findings, update } = view
  const [filter, setFilter] = useState<Filter>('all')
  const summary = cveSummary(image, findings)
  const inFilter = (finding: Vulnerability, value: Filter) => value === 'all' || findingState(finding) === value
  const shown = findings.filter((finding) => inFilter(finding, filter))
  const total = image ? totalFindings(image.counts) : 0
  const newer = updatableTag(update)
  return (
    <Drawer
      title={`CVEs of ${container.name}`}
      subtitle={container.image}
      status={<Pill tone={summary.tone}>{summary.label}</Pill>}
      onClose={onClose}
      footer={
        <>
          <p className="min-w-0 flex-1 basis-40 text-[12px] text-faint">
            {newer
              ? 'A newer image usually contains the fixed packages.'
              : update?.update_available
                ? 'The configuration repository does not define this image, so Nodekeep cannot change its tag.'
                : 'No newer image is known. Fixes arrive with the next release of the image.'}
          </p>
          <Button icon="scan" disabled={scans.busy} onClick={() => void scans.start(container.name, { container: container.name })}>
            {scanLabel(scans, container.name, 'Rescan image')}
          </Button>
          {newer && (
            <Button kind="primary" icon="update" onClick={onUpdate}>
              Update image to {newer}
            </Button>
          )}
        </>
      }
    >
      <div className="mb-4 flex flex-wrap items-center gap-x-4 gap-y-2">
        <ImageState image={container.image} update={update} />
        <Scanned at={image?.last_scanned_at} failed={image?.failed} />
      </div>
      <ScanStatus scans={scans} id={container.name} name={container.name} className="mb-4" />
      {findings.length > 0 && (
        <div className="mb-3.5">
          <FilterButtons
            label="Filter by fix"
            options={filters.map((option) => ({ ...option, count: findings.filter((finding) => inFilter(finding, option.value)).length }))}
            value={filter}
            onChange={setFilter}
          />
        </div>
      )}
      {shown.length === 0 ? (
        <Empty>
          {!summary.scanned
            ? 'This image has not been scanned yet. Scan it to see its vulnerabilities.'
            : findings.length > 0
              ? 'Nothing matches the filter.'
              : total > 0
                ? 'The scan lists only the most severe vulnerabilities of all targets, and those of this image are not among them.'
                : 'The last scan found no known vulnerabilities in this image.'}
        </Empty>
      ) : (
        <ul aria-label="Vulnerabilities" className="flex flex-col gap-2.5">
          {shown.map((finding, index) => (
            <FindingCard key={`${index} ${finding.id} ${finding.package}`} finding={finding} />
          ))}
        </ul>
      )}
      {total > findings.length && findings.length > 0 && (
        <p className="mt-3 text-[12px] text-faint">
          The {findings.length} most severe of {total} are listed.
        </p>
      )}
      <p className="mt-4 text-[12px] text-faint">
        Waivers are entries of <code className="font-mono text-muted">waivers.yaml</code> in the configuration repository, so each of them has an author and a history.
      </p>
    </Drawer>
  )
}
