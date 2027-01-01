import { Link, Navigate, useSearch } from '@tanstack/react-router'
import { type ComponentProps, type ReactNode, useId, useState } from 'react'
import { type ListVulnerabilitiesResponse, type ScanTarget, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { Button, ChangeButton, Fold } from '../ui/action'
import { count, when } from '../ui/format'
import { Columns, Empty, Facts, Load, Note, Page, Rows, Section, Status } from '../ui/parts'
import { NodeFrame } from './node'
import { PatchButton, PlaceAction, ScanButton } from './patch-button'
import { indexOf, likelihood, newVersionOf, reaches, reasonOf, stepFor, versionsOf } from './patches'
import { VersionNote } from './release-notes'
import { nodeTarget } from './place-link'
import { RiskBand, RiskMark } from './risk'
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
      actions={target && <ScanButton target={target} />}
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
    <NodeFrame tab="Security" actions={<ChangeButton word="Scan" subject="the node" change={{ case: 'scan', value: { targets: [nodeTarget] } }} />}>
      <Load from={security}>{(data) => (target ? <Place data={data} target={target} /> : <Empty>Start a scan to see what it has.</Empty>)}</Load>
    </NodeFrame>
  )
}

function Place({ data, target }: { data: ListVulnerabilitiesResponse; target: ScanTarget }) {
  const patches = data.patches.filter((patch) => patch.target === target.id)
  const items = data.vulnerabilities.filter((item) => item.target === target.id)
  const packages = packagesOf(items, indexOf(data).patches)
  const step = stepFor(target, patches)
  const { update } = target
  const [only, ...others] = step.patches
  const button = step.kind === 'take over' || Boolean(only?.harmless)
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
      <RiskBand
        risk={target.risk}
        patched={target.patchedRisk}
        why={
          worst ? (
            <>
              <CveLink id={worst.id} /> in {worst.package}: {reasonOf(worst, target)}
            </>
          ) : (
            'No vulnerability.'
          )
        }
        action={button && <PlaceAction target={target} patches={patches} />}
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

/** How many packages the list shows at first, and how many more each time. */
const packageStep = 20

function Packages({ packages }: { packages: Package[] }) {
  const [length, setLength] = useState(packageStep)
  if (packages.length === 0) return <Empty>No vulnerability.</Empty>
  return (
    <>
      <Rows label="Packages">
        {packages.slice(0, length).map((entry, index) => (
          <PackageRow key={entry.name} entry={entry} first={index === 0} />
        ))}
      </Rows>
      {packages.length > length && <Button word="Show more" className="self-start" onClick={() => setLength(length + packageStep)} />}
    </>
  )
}

function PackageRow({ entry: { name, worst, items, numbers, patch, update }, first }: { entry: Package; first: boolean }) {
  const [open, setOpen] = useState(first)
  const [length, setLength] = useState(5)
  const list = useId()
  return (
    <li>
      <div className="flex items-center gap-x-5 gap-y-2.5 py-2.5 max-md:flex-wrap">
        <Fold open={open} controls={list} onToggle={() => setOpen(!open)}>
          <span className="w-24 flex-none">
            <RiskMark risk={worst.risk} />
          </span>
          <span className="min-w-0">
            <span className="block font-medium wrap-anywhere">{patch?.title ?? name}</span>
            <span className="type-mono text-bone-3 block wrap-anywhere">
              {patch ? versionsOf(patch) : worst.installed}
              {worst.library && ', a library of the app'}
            </span>
          </span>
        </Fold>
        <span className="shrink-0 max-md:flex-1 md:w-40">
          <SeverityBar numbers={numbers} />
        </span>
        <span className="text-bone-3 flex w-28 shrink-0 justify-end text-right type-small">
          {patch ? <PatchButton patch={patch} /> : update ? `Fixed in ${update.to}` : items.every((item) => item.refused) ? 'Nobody will fix it' : 'No patch yet'}
        </span>
      </div>
      {open && (
        <ul id={list} aria-label={`CVEs of ${name}`} className="rows border-rule-1 border-t md:pl-5">
          {items.slice(0, length).map((item) => (
            <CveRow key={item.id} item={item} />
          ))}
          {items.length > length && (
            <li className="py-2.5">
              <Button word="Show more" label={`Show more of ${name}`} onClick={() => setLength(length + 50)} />
            </li>
          )}
        </ul>
      )}
    </li>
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
        {!item.patchId && <AcceptLink id={item.id} />}
      </span>
    </li>
  )
}
