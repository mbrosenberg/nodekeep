import { Link, Navigate, useSearch } from '@tanstack/react-router'
import { type ComponentProps, type ReactNode, useState } from 'react'
import { type ListVulnerabilitiesResponse, type Patch, type ScanTarget, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { Actions, Button, ChangeButton } from '../ui/action'
import { count, when } from '../ui/format'
import { Columns, Empty, Facts, Load, Note, Page, Rows, Section, Status } from '../ui/parts'
import { Strong } from '../ui/strip'
import { type Column, Table } from '../ui/table'
import { NodeFrame } from './node'
import { PatchButton, PlaceAction, ScanButton } from './patch-button'
import { indexOf, likelihood, newVersionOf, reaches, reasonOf, stepFor, versionsOf } from './patches'
import { VersionNote } from './release-notes'
import { nodeTarget } from './place-link'
import { RiskMark, RiskPlate } from './risk'
import { type Package, packagesOf } from './security-groups'
import { AcceptLink, CveLink } from './security-links'
import { SeverityBar, SeverityLegend, SeverityMark } from './severity'
import { totalOf } from './severity-names'
import { useSecurity } from './vulnerabilities'

const path: ComponentProps<typeof Page>['path'] = [{ title: 'Security', link: { to: '/security' } }]

/** The node or one image, with all that a scan has found in it. */
export function PlacePage() {
  const { id } = useSearch({ from: '/security/place' })
  const security = useSecurity()
  const target = security.data?.targets.find((target) => target.id === id)
  return (
    <Page
      title={target?.title ?? 'Security'}
      text={target?.image}
      path={path}
      actions={
        target && (
          <>
            <ScanButton target={target} />
            <MainAction target={target} data={security.data} />
          </>
        )
      }
    >
      {/* After an update, nothing runs with this image any more. */}
      <Load from={security}>{(data) => (target ? <Place data={data} target={target} /> : <Navigate to="/security" replace />)}</Load>
    </Page>
  )
}

/** What a scan has found in the packages of the node. */
export function NodeSecurityPage() {
  const security = useSecurity()
  const target = security.data?.targets.find(({ id }) => id === nodeTarget)
  return (
    <NodeFrame
      tab="Security"
      actions={
        <>
          <ChangeButton word="Scan" subject="the node" change={{ case: 'scan', value: { targets: [nodeTarget] } }} />
          {target && <MainAction target={target} data={security.data} />}
        </>
      }
    >
      <Load from={security}>{(data) => (target ? <Place data={data} target={target} /> : <Empty>Start a scan to see what it has.</Empty>)}</Load>
    </NodeFrame>
  )
}

/** Whether the button that helps a place is there, because the page does not have to say what to think of before. */
function hasAction(target: ScanTarget, patches: Patch[]) {
  const { kind, patches: all } = stepFor(target, patches)
  return kind === 'take over' || Boolean(all[0]?.harmless)
}

function MainAction({ target, data }: { target: ScanTarget; data?: ListVulnerabilitiesResponse }) {
  const patches = data?.patches.filter((patch) => patch.target === target.id) ?? []
  return (
    hasAction(target, patches) && (
      <span data-takes className="contents">
        <PlaceAction target={target} patches={patches} />
      </span>
    )
  )
}

function Place({ data, target }: { data: ListVulnerabilitiesResponse; target: ScanTarget }) {
  const patches = data.patches.filter((patch) => patch.target === target.id)
  const items = data.vulnerabilities.filter((item) => item.target === target.id)
  const ids = new Set(items.map(({ id }) => id))
  const packages = packagesOf(items, indexOf(data).patches)
  const step = stepFor(target, patches)
  const { update } = target
  const [only, ...others] = step.patches
  const button = hasAction(target, patches)
  const [worst] = items
  const problem = target.problem && (
    <Note mark="look" title="It could not be scanned">
      {target.problem}
    </Note>
  )
  const newer = update && (
    <Note
      mark={update.doubt ? 'wrong' : 'better'}
      title={`${target.title} ${newVersionOf(update)}`}
      // The button above does the same if there is nothing else.
      action={!(button && others.length === 0 && only?.id === update.id) && <PatchButton explained patch={update} />}
    >
      {totalOf(update) > 0 ? `It closes ${totalOf(update)} of ${count(totalOf(target), 'CVE')}.` : 'It closes nothing, and is only newer.'} {update.doubt || <VersionNote patch={update} />}
    </Note>
  )
  // Nobody knows what it has, so a risk of zero would be wrong.
  if (!target.scanTime) {
    return (
      <>
        {problem || <Empty>Start a scan to see what it has.</Empty>}
        {update?.doubt && newer}
      </>
    )
  }
  return (
    <>
      {problem}
      <RiskPlate
        of={{ targets: [target], vulnerabilities: items, patches }}
        risk={target.risk}
        patched={target.patchedRisk}
        facts={
          worst
            ? [
                <>
                  <Strong>{ids.size}</Strong> {ids.size === 1 ? 'CVE' : 'CVEs'} in {count(packages.length, 'package')}
                </>,
              ]
            : ['No vulnerability is known.']
        }
        note={
          worst && (
            <span className="line-clamp-2">
              <CveLink id={worst.id} /> in {worst.package}: {reasonOf(worst, target)}
            </span>
          )
        }
      />
      {newer}
      <Columns
        side={
          <Section title="About it">
            <Facts facts={factsOf(target)} />
          </Section>
        }
      >
        <Section title="Packages" note={packages.length > 0 && `${count(items.length, 'CVE')} in ${count(packages.length, 'package')}`} actions={<SeverityLegend />}>
          <Packages key={target.id} packages={packages} />
        </Section>
      </Columns>
    </>
  )
}

function factsOf(target: ScanTarget) {
  const facts: [string, ReactNode][] = [
    ['Reachable from', reaches[target.reach].title],
    ['Packages', count(target.packages, 'package')],
    ['Scanned', target.scanTime ? when(target.scanTime) : 'Not yet'],
  ]
  if (target.signers.length > 0) facts.unshift(['Signed by', <span className="wrap-anywhere">{target.signers.join(', ')}</span>])
  if (target.containers.length > 0) {
    const names = target.containers.map((name) => (
      <Link key={name} to="/containers/$name" params={{ name }} className="link wrap-anywhere">
        {name}
      </Link>
    ))
    facts.unshift(['Runs in', <span className="flex flex-wrap gap-x-3">{names}</span>])
  }
  return facts
}

const columns: Column<Package>[] = [
  {
    title: 'Package',
    width: 270,
    cell: ({ name, worst, patch }) => (
      <>
        <span className="type-name block wrap-anywhere">{patch?.title ?? name}</span>
        <span className="type-mono text-bone-3 block wrap-anywhere">
          {patch ? versionsOf(patch) : worst.installed}
          {worst.library && ', a library of the app'}
        </span>
      </>
    ),
  },
  { title: 'Risk', stack: 'side', width: 110, cell: ({ worst }) => <RiskMark risk={worst.risk} /> },
  { title: 'CVEs', width: 170, cell: ({ numbers }) => <SeverityBar numbers={numbers} /> },
  {
    title: '',
    width: 130,
    cell: ({ patch, update, items }) => <Actions>{patch ? <PatchButton patch={patch} /> : <span className="type-small text-bone-3 md:leading-7">{update ? `Fixed in ${update.to}` : items.every((item) => item.refused) ? 'Nobody will fix it' : 'No patch yet'}</span>}</Actions>,
  },
]

function Packages({ packages }: { packages: Package[] }) {
  return <Table label="Packages" columns={columns} rows={packages} rowKey={({ name }) => name} empty="No vulnerability." detail={{ of: (entry) => <Cves entry={entry} />, label: ({ name, patch }) => patch?.title ?? name }} />
}

function Cves({ entry: { name, items } }: { entry: Package }) {
  const [length, setLength] = useState(5)
  return (
    <div>
      <Rows label={`CVEs of ${name}`}>
        {items.slice(0, length).map((item) => (
          <CveRow key={item.id} item={item} />
        ))}
      </Rows>
      {items.length > length && <Button word="Show more" label={`Show more of ${name}`} onClick={() => setLength(length + 50)} />}
    </div>
  )
}

function CveRow({ item }: { item: Vulnerability }) {
  return (
    <li className="flex items-center gap-x-4 gap-y-1.5 py-2.5 max-md:flex-wrap">
      <span className="w-24 flex-none">
        <RiskMark risk={item.risk} />
      </span>
      <span className="min-w-0 flex-[1_1_220px]">
        <CveLink id={item.id} />
        <span className="second-line line-clamp-2!">{item.title}</span>
      </span>
      <span className="flex w-36 shrink-0 items-start gap-1 max-md:w-auto max-md:flex-1 max-md:items-center max-md:gap-2.5 md:flex-col">
        <SeverityMark severity={item.severity} />
        {item.exploited ? <Status mark="wrong">Attacks are known</Status> : <span className="type-small text-bone-3">{likelihood(item) && `${likelihood(item)} in 30 days`}</span>}
      </span>
      <span className="flex shrink-0 justify-end md:w-20">
        {!item.patchId && <AcceptLink ids={[item.id]} targets={[item.target]} />}
      </span>
    </li>
  )
}
