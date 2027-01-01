import { type ReactNode, useCallback, useMemo, useState } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { type AcceptedVulnerability, type ListVulnerabilitiesResponse, type Patch, Reach, type ScanTarget, Severity, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { Actions, Button, ChangeButton } from '../ui/action'
import { CheckBox } from '../ui/form'
import { count, nameOf, sum, when } from '../ui/format'
import { Icon } from '../ui/icons'
import { EntryPage, Line, Load, Note, Status, Table } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { isOpen } from './hardening-filter'
import { PatchAll, PatchButton, ScanButton } from './patch-button'
import { VersionNote } from './release-notes'
import { harmless, indexOf, likelihood, versionsOf } from './patches'
import { RestartNote } from './restart-note'
import { RiskMark } from './risk'
import { type Facts, nothing, type Trait, wordsOf } from './security-filter'
import { cvesOf } from './security-groups'
import { AcceptLink, CveLink, PlaceLink } from './security-links'
import { Filtered } from './security-list'
import { SeverityBar, SeverityMark } from './severity'
import { severities, totalOf } from './severity-names'
import { useSecurityFilter } from './use-security-filter'
import { useHardening, useSecurity } from './vulnerabilities'

/** What all pages about security have in common. */
export function SecurityFrame({ tab, text, actions, children }: { tab: string; text?: string; actions: ReactNode; children: ReactNode }) {
  const { data } = useSecurity()
  const { where } = useSecurityFilter()
  const open = useHardening().data?.rules.filter(isOpen).length
  return (
    // The place stays the same from one list to the next.
    <EntryPage entry="security" tab={tab} text={text} actions={actions} search={{ where }} counts={{ Patches: data?.patches.length, CVEs: data?.totals?.vulnerabilities, Hardening: open }}>
      {children}
    </EntryPage>
  )
}

export function SecurityPage({ tab, children }: { tab: string; children: (data: ListVulnerabilitiesResponse) => ReactNode }) {
  const security = useSecurity()
  const { data } = security
  const failed = data?.targets.filter((target) => target.problem) ?? []
  return (
    <SecurityFrame
      tab={tab}
      text={data && (data.scanTime ? `Scanned ${when(data.scanTime)}, ${count(data.targets.length - 1, 'image')} and the node.` : 'Nobody has looked for vulnerabilities yet.')}
      actions={<ChangeButton word="Scan" subject="everything" change={{ case: 'scan', value: {} }} />}
    >
      {failed.map((target) => (
        <Note key={target.id} mark="look" title={`${target.image || target.title} could not be scanned`} action={<ScanButton target={target} />}>
          {target.problem}
        </Note>
      ))}
      <RestartNote />
      <Load from={security}>{children}</Load>
    </SecurityFrame>
  )
}

/** The severity that a filter can have, because nobody chooses unknown ones. */
const filterSeverity = (severity: Severity) => severity || Severity.LOW

export function PatchesPage() {
  return <SecurityPage tab="Patches">{(data) => <Patches data={data} />}</SecurityPage>
}

function Patches({ data }: { data: ListVulnerabilitiesResponse }) {
  const [chosen, setChosen] = useState<string[]>([])
  const propose = usePropose()
  const { targets } = useMemo(() => indexOf(data), [data])
  const factsOf = useCallback(
    (patch: Patch): Facts => {
      const target = targets.get(patch.target)
      return {
        targets: target ? [target] : [],
        severities: severities.flatMap(([kind, severity]) => (patch[kind] > 0 ? [severity] : [])),
        words: wordsOf(patch.title, patch.target, target?.title),
      }
    },
    [targets],
  )
  const only = useMemo(
    () => ({
      attacked: (patch: Patch) => patch.exploited,
      internet: (patch: Patch) => targets.get(patch.target)?.reach === Reach.INTERNET,
      newer: (patch: Patch) => totalOf(patch) === 0,
    }),
    [targets],
  )
  const apply = (patches: Patch[]) => propose.mutate({ case: 'applyPatches', value: { patchIds: patches.map((patch) => patch.id) } })
  return (
    <Filtered items={data.patches} targets={data.targets} factsOf={factsOf} rowsOf={(items) => items} none="All patches" only={only} search="Package, image or app">
      {(rows) => {
        // A scan or a filter can take one away while it is chosen.
        const selected = rows.filter((patch) => chosen.includes(patch.id) && !patch.doubt)
        // A new first number can need other settings, so somebody has to choose it.
        const all = harmless(rows)
        const closed = sum(all.map(totalOf))
        return (
          <>
            {(all.length > 1 || selected.length > 0) && (
              <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
                <p className="type-sentence text-bone-2 min-w-0 flex-1 basis-60">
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
                    <span className="flex items-start gap-3 [&>input]:mt-0.5">
                      {patch.doubt ? (
                        <span className="size-4 flex-none max-md:size-5" />
                      ) : (
                        <CheckBox
                          label={`Choose ${patch.title}`}
                          checked={chosen.includes(patch.id)}
                          onChange={(checked) => setChosen(checked ? [...chosen, patch.id] : chosen.filter((id) => id !== patch.id))}
                        />
                      )}
                      <span className="min-w-0">
                        <span className="type-name block break-words">{patch.title}</span>
                        <span className="type-mono text-bone-3 block wrap-anywhere">{versionsOf(patch)}</span>
                        {targets.get(patch.target)?.title !== patch.title && (
                          <span className="block md:hidden">
                            <Places ids={[patch.target]} targets={targets} />
                          </span>
                        )}
                      </span>
                    </span>
                  ),
                },
                { title: 'Where', wide: true, cell: (patch) => <Places ids={[patch.target]} targets={targets} /> },
                { title: 'Risk before and after', cell: (patch) => <Effect patch={patch} /> },
                { title: 'Closes', cell: (patch) => <SeverityBar numbers={patch} /> },
                {
                  title: '',
                  cell: (patch) => (
                    <Actions>
                      <PatchButton patch={patch} />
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

/** What a patch does to the risk of what it changes. */
function Effect({ patch }: { patch: Patch }) {
  return (
    <>
      {totalOf(patch) === 0 ? (
        <span className="text-bone-3">Closes nothing, only newer</span>
      ) : (
        <span className="flex items-center gap-2">
          <RiskMark risk={patch.risk} />
          <Icon name="arrow" className="text-bone-3" />
          <RiskMark risk={patch.remainingRisk} />
        </span>
      )}
      {patch.doubt ? (
        <Line mark="wrong" className="mt-0.5">
          It may be from somebody else
        </Line>
      ) : (
        patch.major && (
          <span className="second-line">
            <VersionNote patch={patch} />
          </span>
        )
      )}
    </>
  )
}

/** How many places a row names. */
const mostPlaces = 4

function Places({ ids, targets }: { ids: string[]; targets: Map<string, ScanTarget> }) {
  const found = ids.flatMap((id) => targets.get(id) ?? [])
  return (
    <span className="flex flex-wrap gap-x-3">
      {found.slice(0, mostPlaces).map((target) => (
        <PlaceLink key={target.id} target={target} />
      ))}
      {found.length > mostPlaces && <span className="text-bone-3">and {count(found.length - mostPlaces, 'other')}</span>}
    </span>
  )
}

/** What somebody can choose among the CVEs. Those that are accepted are a list of their own. */
const cveTraits: Trait[] = ['patch', 'no-patch', 'attacked', 'internet', 'accepted']

export function VulnerabilitiesPage() {
  const { only } = useSecurityFilter()
  return <SecurityPage tab="CVEs">{(data) => (only === 'accepted' ? <Accepted data={data} /> : <Vulnerabilities data={data} />)}</SecurityPage>
}

function Vulnerabilities({ data }: { data: ListVulnerabilitiesResponse }) {
  const { targets, patches } = indexOf(data)
  const factsOf = (item: Vulnerability): Facts => {
    const target = targets.get(item.target)
    return {
      targets: target ? [target] : [],
      severities: [filterSeverity(item.severity)],
      words: wordsOf(item.id, item.title, item.package, item.target, target?.title),
    }
  }
  const only = {
    patch: (item: Vulnerability) => item.patchId !== '',
    'no-patch': (item: Vulnerability) => item.patchId === '',
    attacked: (item: Vulnerability) => item.exploited,
    internet: (item: Vulnerability) => targets.get(item.target)?.reach === Reach.INTERNET,
  }
  return (
    <Filtered items={data.vulnerabilities} targets={data.targets} factsOf={factsOf} none="All CVEs" only={only} offers={cveTraits} rowsOf={(items) => cvesOf(items, patches)} search="CVE, package or app">
      {(rows) => (
        <Table
          label="Vulnerabilities"
          rows={rows}
          rowKey={({ id }) => id}
          empty={!data.scanTime ? 'Start a scan to see what this node has.' : data.vulnerabilities.length > 0 ? nothing : 'No vulnerability.'}
          columns={[
            {
              title: 'Vulnerability',
              cell: ({ id, worst }) => (
                <>
                  <CveLink id={id} />
                  <span className="second-line line-clamp-2!">{worst.title}</span>
                </>
              ),
            },
            { title: 'Risk', cell: ({ worst }) => <RiskMark risk={worst.risk} /> },
            {
              title: 'Severity',
              wide: true,
              cell: ({ worst }) => (
                <span className="flex items-center gap-2">
                  <SeverityMark severity={worst.severity} /> {worst.score > 0 && <span className="type-mono text-bone-3">{worst.score.toFixed(1)}</span>}
                </span>
              ),
            },
            {
              title: 'Where',
              cell: ({ targets: ids, packages }) => (
                <>
                  <Places ids={ids} targets={targets} />
                  <span className="type-mono text-bone-3 block wrap-anywhere">{packages.join(', ')}</span>
                </>
              ),
            },
            { title: 'Attack within 30 days', wide: true, cell: ({ worst }) => (worst.exploited ? <Status mark="wrong">known already</Status> : likelihood(worst)) },
            {
              title: '',
              cell: ({ id, patches }) => (
                <Actions about={{ kind: SubjectKind.VULNERABILITY, name: id }}>{patches.length > 0 ? <PatchAll subject={id} patches={patches} /> : <AcceptLink id={id} />}</Actions>
              ),
            },
          ]}
        />
      )}
    </Filtered>
  )
}

/** What somebody lives with for now. It does not count. */
function Accepted({ data }: { data: ListVulnerabilitiesResponse }) {
  const factsOf = (item: AcceptedVulnerability): Facts => ({
    // A risk belongs to the name of an image, which more than one image can have.
    targets: data.targets.filter((target) => (target.image || target.id) === item.target),
    severities: [filterSeverity(item.severity)],
    words: wordsOf(item.id, item.target, item.targetTitle, item.reason),
  })
  return (
    <Filtered items={data.accepted} targets={data.targets} factsOf={factsOf} rowsOf={(items) => items} none="All CVEs" offers={cveTraits} search="CVE, app or reason">
      {(rows) => (
        <>
          <p className="type-sentence text-bone-2">An accepted risk is not counted. It comes back when its time is over, or when it turns out to be worse.</p>
          <Table
            label="Accepted"
            rows={rows}
            rowKey={(item) => `${item.id} ${item.target}`}
            empty={data.accepted.length > 0 ? nothing : 'No risk is accepted.'}
            columns={[
              {
                title: 'Vulnerability',
                cell: (item) => <CveLink id={item.id} />,
              },
              { title: 'Severity', cell: (item) => <SeverityMark severity={item.severity} /> },
              { title: 'Where', cell: (item) => item.targetTitle },
              { title: 'Reason', cell: (item) => <span>{item.reason}</span> },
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
    </Filtered>
  )
}

export function EndButton({ id, target }: { id: string; target: string }) {
  return <ChangeButton word="End" subject={`the acceptance of ${id}`} change={{ case: 'endAcceptance', value: { id, target } }} />
}
