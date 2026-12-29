import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { type ReactNode, useDeferredValue, useMemo, useState } from 'react'
import { HardeningState } from '../gen/nodekeep/v1/hardening_pb'
import { type ListVulnerabilitiesResponse, type Patch, PatchKind, type ScanTarget, Severity, TargetKind, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { Actions, Button, ButtonLink, ChangeButton, Filters } from '../ui/action'
import { SearchField } from '../ui/form'
import { count, nameOf, when } from '../ui/format'
import { Load, Note, Page, Table, Tabs } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { Counts, SeverityMark } from './severity'
import { likelihood, reaches, useHardening, useSecurity, versionsOf } from './vulnerabilities'

const places: Record<TargetKind, string> = {
  [TargetKind.UNSPECIFIED]: '', [TargetKind.NODE]: 'Node', [TargetKind.PLATFORM]: 'Platform', [TargetKind.APP]: 'App', [TargetKind.CONTAINER]: 'Container',
}

const closes = (patch: Patch) => patch.critical + patch.high + patch.medium + patch.low
const patchWord = (patch: Patch) => (closes(patch) > 0 ? 'Apply patch' : 'Update')

export function PatchButton({ patch, quiet }: { patch: Patch; quiet?: boolean }) {
  return <ChangeButton word={patchWord(patch)} quiet={quiet} subject={patch.title} change={{ case: 'applyPatches', value: { patchIds: [patch.id] } }} />
}

/** What all pages about security have in common. */
export function SecurityFrame({ text, actions, children }: { text?: string; actions: ReactNode; children: ReactNode }) {
  const { data } = useSecurity()
  const open = useHardening().data?.rules.filter((rule) => rule.state === HardeningState.OPEN).length
  const amount = (number?: number) => (number ? ` (${number})` : '')
  return (
    <Page title="Security" text={text} actions={actions}>
      <Tabs
        label="Security"
        tabs={[
          { title: `Patches${amount(data?.patches.length)}`, link: { to: '/security' } },
          { title: `CVEs${amount(data?.vulnerabilities.length)}`, link: { to: '/security/cves' } },
          { title: `Accepted CVEs${amount(data?.accepted.length)}`, link: { to: '/security/accepted' } },
          { title: `Hardening${amount(open)}`, link: { to: '/security/hardening' } },
        ]}
      />
      {children}
    </Page>
  )
}

function SecurityPage({ children }: { children: (data: ListVulnerabilitiesResponse) => ReactNode }) {
  const security = useSecurity()
  const { data } = security
  const failed = data?.targets.filter((target) => target.problem) ?? []
  return (
    <SecurityFrame
      text={data && (data.scanTime ? `Scanned ${when(data.scanTime)}, ${count(data.targets.length - 1, 'image')} and the node.` : 'Nobody has looked for vulnerabilities yet.')}
      actions={<ChangeButton word="Scan" subject="everything" change={{ case: 'scan', value: {} }} />}
    >
      {failed.map((target) => (
        <Note key={target.id} tone="high" title={`${target.image || target.title} could not be scanned`} action={<ScanButton target={target} />}>
          {target.problem}
        </Note>
      ))}
      {data && data.restartFor.length > 0 && (
        <Note tone="high" title="The node has to restart">
          It still uses older versions of {data.restartFor.join(', ')}. Until then, their vulnerabilities stay.
        </Note>
      )}
      <Load from={security}>{children}</Load>
    </SecurityFrame>
  )
}

function ScanButton({ target }: { target: ScanTarget }) {
  return <ChangeButton word="Scan" subject={target.title} change={{ case: 'scan', value: { targets: [target.id] } }} />
}

const targetsOf = (data: ListVulnerabilitiesResponse) => new Map(data.targets.map((target) => [target.id, target]))

function reasonOf(patch: Patch, target?: ScanTarget) {
  if (closes(patch) === 0) return patch.major ? 'A new first number, so read its notes first' : 'Closes nothing, only newer'
  if (patch.exploited) return <span className="text-critical">Attacks are known</span>
  if (patch.kind === PatchKind.PACKAGE) return 'Part of the node'
  return target && reaches[target.reach].text
}

export function PatchesPage() {
  return <SecurityPage>{(data) => <Patches data={data} />}</SecurityPage>
}

function Patches({ data }: { data: ListVulnerabilitiesResponse }) {
  const [chosen, setChosen] = useState<string[]>([])
  const propose = usePropose()
  const targets = targetsOf(data)
  // A scan can take one away while it is chosen.
  const selected = data.patches.filter((patch) => chosen.includes(patch.id))
  // A new first number can need other settings, so somebody has to choose it.
  const all = data.patches.filter((patch) => closes(patch) > 0 && !patch.major)
  const closed = all.reduce((sum, patch) => sum + closes(patch), 0)
  const apply = (patches: Patch[]) => propose.mutate({ case: 'applyPatches', value: { patchIds: patches.map((patch) => patch.id) } })
  return (
    <>
      {(all.length > 1 || selected.length > 0) && (
        <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
          <p className="text-muted min-w-0 flex-1 basis-60 font-sans">
            {selected.length > 0 ? `${selected.length} chosen` : `${all.length} patches close ${count(closed, 'vulnerability', 'vulnerabilities')}.`}
          </p>
          {selected.length > 0 ? (
            <Button word="Apply selected" disabled={propose.isPending} onClick={() => apply(selected)} />
          ) : (
            <Button word="Apply all patches" disabled={propose.isPending} onClick={() => apply(all)} />
          )}
        </div>
      )}
      <Table
        label="Patches"
        rows={data.patches}
        rowKey={(patch) => patch.id}
        empty={data.scanTime ? 'Everything is up to date.' : 'Start a scan to see what this node needs.'}
        columns={[
          {
            title: 'Patch',
            cell: (patch) => (
              <span className="flex items-center gap-3.5">
                <input
                  type="checkbox"
                  aria-label={`Choose ${patch.title}`}
                  checked={chosen.includes(patch.id)}
                  onChange={(event) => setChosen(event.target.checked ? [...chosen, patch.id] : chosen.filter((id) => id !== patch.id))}
                  className="accent-primary size-4 flex-none max-md:size-5"
                />
                <span className="min-w-0">
                  <span className="block font-semibold break-words">{patch.title}</span>
                  <span className="text-muted block wrap-anywhere">{versionsOf(patch, targets.get(patch.target))}</span>
                </span>
              </span>
            ),
          },
          { title: 'Where', wide: true, cell: (patch) => places[targets.get(patch.target)?.kind ?? TargetKind.UNSPECIFIED] },
          { title: 'Closes', cell: (patch) => <Counts numbers={patch} /> },
          { title: 'Matters because', wide: true, cell: (patch) => <span className="font-sans">{reasonOf(patch, targets.get(patch.target))}</span> },
          {
            title: '',
            cell: (patch) => (
              <Actions>
                <PatchButton quiet patch={patch} />
              </Actions>
            ),
          },
        ]}
      />
    </>
  )
}

const filters: { title: string; matches: (item: Vulnerability) => boolean }[] = [
  { title: 'All', matches: () => true },
  { title: 'Critical', matches: (item) => item.severity === Severity.CRITICAL },
  { title: 'High', matches: (item) => item.severity === Severity.HIGH },
  { title: 'With a patch', matches: (item) => item.patchId !== '' },
  { title: 'No patch yet', matches: (item) => item.patchId === '' },
]

export function VulnerabilitiesPage() {
  return <SecurityPage>{(data) => <Vulnerabilities data={data} />}</SecurityPage>
}

function Vulnerabilities({ data }: { data: ListVulnerabilitiesResponse }) {
  const { target, text = '' } = useSearch({ from: '/security/cves' })
  const navigate = useNavigate({ from: '/security/cves' })
  const [filter, setFilter] = useState(0)
  const wanted = useDeferredValue(text)
  const targets = useMemo(() => targetsOf(data), [data])
  const patches = useMemo(() => new Map(data.patches.map((patch) => [patch.id, patch])), [data])
  const found = useMemo(() => {
    const terms = wanted.toLowerCase().split(/\s+/)
    return data.vulnerabilities.filter((item) => {
      if (target && item.target !== target) return false
      const about = [item.id, item.title, item.package, item.target, targets.get(item.target)?.title].join(' ').toLowerCase()
      return terms.every((term: string) => about.includes(term))
    })
  }, [data, target, targets, wanted])
  const rows = found.filter(filters[filter]?.matches ?? (() => true))
  const only = target ? targets.get(target) : undefined
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        <Filters filters={filters.map(({ title, matches }) => `${title} ${found.filter(matches).length}`)} chosen={filter} onChoose={setFilter} />
        <div className="ml-auto w-64 max-md:w-full">
          <SearchField title="CVE, package or app" value={text} onChange={(text) => void navigate({ search: { target, text: text || undefined }, replace: true })} />
        </div>
      </div>
      {only && (
        <Note
          tone="calm"
          title={only.image || only.title}
          action={
            <>
              <ScanButton target={only} />
              <ButtonLink word="Show all" to="/security/cves" />
            </>
          }
        >
          {[only.containers.length > 0 && `Runs in ${only.containers.join(', ')}`, only.scanTime && `scanned ${when(only.scanTime)}`, only.scanTime && count(only.packages, 'package')].filter(Boolean).join(', ')}
        </Note>
      )}
      <Table
        label="Vulnerabilities"
        rows={rows}
        rowKey={(item) => `${item.id} ${item.target} ${item.package}`}
        empty={data.scanTime ? 'No vulnerability.' : 'Start a scan to see what this node has.'}
        columns={[
          {
            title: 'Vulnerability',
            cell: (item) => (
              <>
                <Link to="/security/cves/$id" params={{ id: item.id }} className="link font-semibold">
                  {item.id}
                </Link>
                <span className="text-muted line-clamp-2 font-sans">{item.title}</span>
              </>
            ),
          },
          { title: 'Severity', cell: (item) => <SeverityMark severity={item.severity} /> },
          {
            title: 'Package',
            cell: (item) => (
              <>
                <span className="wrap-anywhere">{item.package}</span>
                <span className="text-muted block wrap-anywhere">{item.installed}</span>
              </>
            ),
          },
          { title: 'Where', cell: (item) => targets.get(item.target)?.title },
          { title: 'Score', wide: true, cell: (item) => item.score > 0 && item.score.toFixed(1) },
          { title: 'Attack within 30 days', wide: true, cell: (item) => (item.exploited ? <span className="text-critical">known already</span> : likelihood(item)) },
          { title: 'Reachable from', wide: true, cell: (item) => reaches[targets.get(item.target)?.reach ?? 0].title },
          {
            title: '',
            cell: (item) => {
              const patch = patches.get(item.patchId)
              return <Actions>{patch ? <PatchButton quiet patch={patch} /> : <ButtonLink word="Accept" to="/security/cves/$id" params={{ id: item.id }} hash="accept" aria-label={`Accept ${item.id}`} />}</Actions>
            },
          },
        ]}
      />
    </>
  )
}

export function AcceptedPage() {
  return (
    <SecurityPage>
      {({ accepted }) => (
        <>
          <p className="text-muted font-sans">An accepted risk is not counted. It comes back when its time is over, or when it turns out to be worse.</p>
          <Table
            label="Accepted"
            rows={accepted}
            rowKey={(item) => `${item.id} ${item.target}`}
            empty="No risk is accepted."
            columns={[
              {
                title: 'Vulnerability',
                cell: (item) => (
                  <Link to="/security/cves/$id" params={{ id: item.id }} className="link font-semibold">
                    {item.id}
                  </Link>
                ),
              },
              { title: 'Severity', cell: (item) => <SeverityMark severity={item.severity} /> },
              { title: 'Where', cell: (item) => item.targetTitle },
              { title: 'Reason', cell: (item) => <span className="font-sans">{item.reason}</span> },
              { title: 'By', wide: true, cell: (item) => nameOf(item.actor) },
              { title: 'Until', cell: (item) => item.untilTime && when(item.untilTime) },
              {
                title: '',
                cell: (item) => (
                  <Actions>
                    <EndButton id={item.id} target={item.target} />
                  </Actions>
                ),
              },
            ]}
          />
        </>
      )}
    </SecurityPage>
  )
}

export function EndButton({ id, target }: { id: string; target: string }) {
  return <ChangeButton word="End" subject={`the acceptance of ${id}`} change={{ case: 'endAcceptance', value: { id, target } }} />
}
