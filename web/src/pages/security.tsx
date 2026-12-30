import { Link } from '@tanstack/react-router'
import { type ReactNode, useCallback, useMemo, useState } from 'react'
import { HardeningState } from '../gen/nodekeep/v1/hardening_pb'
import { type AcceptedVulnerability, type ListVulnerabilitiesResponse, type Patch, PatchKind, Reach, type ScanTarget, Severity, TargetKind, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { count, nameOf, when } from '../ui/format'
import { Load, Note, Page, Table, Tabs } from '../ui/parts'
import { sections } from '../ui/sections'
import { usePropose } from '../ui/propose'
import { RestartNote } from './restart-note'
import type { Facts } from './security-filter'
import { Filtered } from './security-list'
import { Counts, SeverityMark } from './severity'
import { useSecurityFilter } from './use-security-filter'
import { likelihood, majorNote, reaches, useHardening, useSecurity, versionsOf } from './vulnerabilities'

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
  const { where } = useSecurityFilter()
  // The place stays the same from one list to the next.
  const tabs = sections.security.tabs.map((tab) => ({ ...tab, link: { ...tab.link, search: { where } } }))
  const open = useHardening().data?.rules.filter((rule) => rule.state === HardeningState.OPEN).length
  return (
    <Page title="Security" text={text} actions={actions}>
      <Tabs label="Security" tabs={tabs} counts={{ Patches: data?.patches.length, CVEs: data?.vulnerabilities.length, 'Accepted CVEs': data?.accepted.length, Hardening: open }} />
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
      <RestartNote />
      <Load from={security}>{children}</Load>
    </SecurityFrame>
  )
}

function ScanButton({ target }: { target: ScanTarget }) {
  return <ChangeButton word="Scan" subject={target.title} change={{ case: 'scan', value: { targets: [target.id] } }} />
}

const nothing = 'Nothing fits what you have chosen.'

/** The severity that a filter can have, because nobody chooses unknown ones. */
const filterSeverity = (severity: Severity) => severity || Severity.LOW

const targetsOf = (data: ListVulnerabilitiesResponse) => new Map(data.targets.map((target) => [target.id, target]))

function reasonOf(patch: Patch, target?: ScanTarget) {
  if (patch.major) return <span className="text-medium">{majorNote}</span>
  if (closes(patch) === 0) return 'Closes nothing, only newer'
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
  const targets = useMemo(() => targetsOf(data), [data])
  const factsOf = useCallback(
    (patch: Patch): Facts => {
      const target = targets.get(patch.target)
      return {
        targets: target ? [target] : [],
        severities: ([[Severity.CRITICAL, patch.critical], [Severity.HIGH, patch.high], [Severity.MEDIUM, patch.medium], [Severity.LOW, patch.low]] as const).flatMap(([severity, number]) => (number > 0 ? [severity] : [])),
        traits: { attacked: patch.exploited, internet: target?.reach === Reach.INTERNET, newer: closes(patch) === 0 },
        words: [patch.title, patch.target, target?.title],
      }
    },
    [targets],
  )
  const apply = (patches: Patch[]) => propose.mutate({ case: 'applyPatches', value: { patchIds: patches.map((patch) => patch.id) } })
  return (
    <Filtered items={data.patches} targets={data.targets} factsOf={factsOf} none="All patches" only={['attacked', 'internet', 'newer']} search="Package, image or app">
      {(rows) => {
        // A scan or a filter can take one away while it is chosen.
        const selected = rows.filter((patch) => chosen.includes(patch.id))
        // A new first number can need other settings, so somebody has to choose it.
        const all = rows.filter((patch) => closes(patch) > 0 && !patch.major)
        const closed = all.reduce((sum, patch) => sum + closes(patch), 0)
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
              rows={rows}
              rowKey={(patch) => patch.id}
              empty={!data.scanTime ? 'Start a scan to see what this node needs.' : data.patches.length > 0 ? nothing : 'Everything is up to date.'}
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
      }}
    </Filtered>
  )
}

export function VulnerabilitiesPage() {
  return <SecurityPage>{(data) => <Vulnerabilities data={data} />}</SecurityPage>
}

/** Tells about the only image that a filter leaves, and scans it. */
function TargetNote({ target }: { target: ScanTarget }) {
  return (
    <Note tone="calm" title={target.image || target.title} action={<ScanButton target={target} />}>
      {[target.containers.length > 0 && `Runs in ${target.containers.join(', ')}`, target.scanTime && `scanned ${when(target.scanTime)}`, target.scanTime && count(target.packages, 'package')].filter(Boolean).join(', ')}
    </Note>
  )
}

function Vulnerabilities({ data }: { data: ListVulnerabilitiesResponse }) {
  const targets = useMemo(() => targetsOf(data), [data])
  const patches = useMemo(() => new Map(data.patches.map((patch) => [patch.id, patch])), [data])
  const factsOf = useCallback(
    (item: Vulnerability): Facts => {
      const target = targets.get(item.target)
      return {
        targets: target ? [target] : [],
        severities: [filterSeverity(item.severity)],
        traits: { patch: item.patchId !== '', 'no-patch': item.patchId === '', attacked: item.exploited, internet: target?.reach === Reach.INTERNET },
        words: [item.id, item.title, item.package, item.target, target?.title],
      }
    },
    [targets],
  )
  return (
    <Filtered items={data.vulnerabilities} targets={data.targets} factsOf={factsOf} none="All CVEs" only={['patch', 'no-patch', 'attacked', 'internet']} search="CVE, package or app">
      {(rows, [first, ...others]) => (
        <>
          {first && others.length === 0 && <TargetNote target={first} />}
          <Table
            label="Vulnerabilities"
            rows={rows}
            rowKey={(item) => `${item.id} ${item.target} ${item.package}`}
            empty={!data.scanTime ? 'Start a scan to see what this node has.' : data.vulnerabilities.length > 0 ? nothing : 'No vulnerability.'}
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
      )}
    </Filtered>
  )
}

export function AcceptedPage() {
  return <SecurityPage>{(data) => <Accepted data={data} />}</SecurityPage>
}

function Accepted({ data }: { data: ListVulnerabilitiesResponse }) {
  const factsOf = useCallback(
    (item: AcceptedVulnerability): Facts => ({
      // A risk belongs to the name of an image, which more than one image can have.
      targets: data.targets.filter((target) => (target.image || target.id) === item.target),
      severities: [filterSeverity(item.severity)],
      traits: {},
      words: [item.id, item.target, item.targetTitle, item.reason],
    }),
    [data],
  )
  return (
    <>
      <p className="text-muted font-sans">An accepted risk is not counted. It comes back when its time is over, or when it turns out to be worse.</p>
      <Filtered items={data.accepted} targets={data.targets} factsOf={factsOf} search="CVE, app or reason">
        {(rows) => (
          <Table
            label="Accepted"
            rows={rows}
            rowKey={(item) => `${item.id} ${item.target}`}
            empty={data.accepted.length > 0 ? nothing : 'No risk is accepted.'}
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
        )}
      </Filtered>
    </>
  )
}

export function EndButton({ id, target }: { id: string; target: string }) {
  return <ChangeButton word="End" subject={`the acceptance of ${id}`} change={{ case: 'endAcceptance', value: { id, target } }} />
}
