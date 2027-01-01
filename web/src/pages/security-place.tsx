import { Link, Navigate, useSearch } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { type ListVulnerabilitiesResponse, type Patch, type ScanTarget, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { Actions, Button, ChangeButton } from '../ui/action'
import { count, listOf, sum, when } from '../ui/format'
import { Columns, Empty, Facts, Load, Note, Rows, Section, Status } from '../ui/parts'
import { Strong } from '../ui/strip'
import { type Column, Table } from '../ui/table'
import { PatchButton } from './patch-button'
import { likelihood, newest, newVersionOf, reaches, reasonOf, versionsOf } from './patches'
import { VersionNote } from './release-notes'
import { linkToTarget } from './place-link'
import { RiskMark, RiskPlate } from './risk'
import { type Package, packagesOf } from './security-groups'
import { AcceptLink, CveLink } from './security-links'
import { SeverityBar, SeverityLegend, SeverityMark } from './severity'
import { totalOf } from './severity-names'
import { tagOf } from './versions'
import { useSecuritySummary } from './vulnerabilities'

/** Leads from the address of an image to the page that has what a scan has found in it: that of its app, or of its container. */
export function PlacePage() {
  const { id } = useSearch({ from: '/security/place' })
  const security = useSecuritySummary()
  return (
    <Load from={security}>
      {({ targets }) => {
        const target = targets.find((target) => target.id === id)
        // After an update, nothing runs with this image any more.
        return <Navigate {...(target ? linkToTarget(target) : { to: '/security' })} replace />
      }}
    </Load>
  )
}

interface PlaceProps {
  data: ListVulnerabilitiesResponse
  /** The images of an app or of a container. */
  targets: ScanTarget[]
  /** What to show besides the packages, if that is not what there is to say about a single one. */
  more?: ReactNode
}

/** What a scan has found, and what to do about it. */
export function Place({ data, targets, more }: PlaceProps) {
  const ids = new Set(targets.map(({ id }) => id))
  const patches = data.patches.filter((patch) => ids.has(patch.target))
  const scanned = targets.filter(({ scanTime }) => scanTime).toSorted((a, b) => b.risk - a.risk)
  const items = data.vulnerabilities.filter((item) => ids.has(item.target))
  const [target, ...others] = scanned
  const worst = items.find((item) => item.target === target?.id)
  const cves = new Set(items.map(({ id }) => id)).size
  const packages = new Set(items.map((item) => `${item.target} ${item.package}`))
  // The button at the top installs the newer versions of all images, so the only one needs no button of its own.
  const updates = newest(targets.flatMap(({ update, workloads }) => (update && workloads.length > 0 ? [update] : [])))
  const isOffered = (patch: Patch) => updates.length === 1 && updates[0]?.id === patch.id
  return (
    <>
      {targets.map(({ id, title, problem }) => problem && <Note key={id} mark="look" title={targets.length > 1 ? `${title} could not be scanned` : 'It could not be scanned'}>{problem}</Note>)}
      {target ? (
        <RiskPlate
          of={{ targets: scanned, vulnerabilities: items, patches }}
          risk={target.risk}
          patched={Math.max(...scanned.map(({ patchedRisk }) => patchedRisk))}
          facts={
            worst
              ? [
                  <>
                    <Strong>{cves}</Strong> {cves === 1 ? 'CVE' : 'CVEs'} in {count(packages.size, 'package')}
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
      ) : (
        // Nobody knows what it has, so a risk of zero would be wrong.
        targets.every(({ problem }) => !problem) && (
          <Empty action={ids.size > 0 && <ChangeButton word="Scan" subject={listOf(targets.map(nameOf))} change={{ case: 'scan', value: { targets: [...ids] } }} />}>Start a scan to see what it has.</Empty>
        )
      )}
      {targets.map((target) => target.update && (target.scanTime || target.update.doubt) && <Newer key={target.id} target={target} update={target.update} isOffered={isOffered(target.update)} />)}
      {target &&
        (more === undefined && others.length === 0 ? (
          <Columns
            side={
              <Section title="About it">
                <Facts facts={factsOf(target)} />
              </Section>
            }
          >
            <Found items={items} patches={patches} targets={scanned} />
          </Columns>
        ) : (
          <Found items={items} patches={patches} targets={scanned} />
        ))}
      {more}
    </>
  )
}

/** What people know an image by: its containers, if any run with it. */
const nameOf = ({ title, containers }: ScanTarget) => (containers.length > 0 ? listOf(containers) : title)

function Newer({ target, update, isOffered }: { target: ScanTarget; update: Patch; isOffered: boolean }) {
  return (
    <Note mark={update.doubt ? 'wrong' : 'better'} title={`${nameOf(target)}: ${newVersionOf(update)}`} action={!isOffered && <PatchButton explained patch={update} />}>
      {totalOf(update) > 0 ? `It closes ${totalOf(update)} of ${count(totalOf(target), 'CVE')}.` : 'It closes nothing, and is only newer.'} {update.doubt || <VersionNote patch={update} />}
    </Note>
  )
}

/** The packages with a vulnerability. Those of several images are in groups. */
function Found({ items, patches, targets }: { items: Vulnerability[]; patches: Patch[]; targets: ScanTarget[] }) {
  const index = new Map(patches.map((patch) => [patch.id, patch]))
  const parts = targets.map((target) => ({ key: target.id, title: nameOf(target), note: tagOf(target.image), rows: packagesOf(items.filter((item) => item.target === target.id), index) })).filter(({ rows }) => rows.length > 0)
  const total = sum(parts.map(({ rows }) => rows.length))
  return (
    <Section title="Packages" note={total > 0 && `${count(items.length, 'CVE')} in ${count(total, 'package')}`} actions={<SeverityLegend />}>
      <Table
        label="Packages"
        columns={columns}
        {...(parts.length > 1 ? { groups: parts } : { rows: parts[0]?.rows ?? [] })}
        rowKey={({ name, worst }) => (targets.length > 1 ? `${targets.find(({ id }) => id === worst.target)?.containers[0]}/${name}` : name)}
        empty="No vulnerability."
        detail={{ of: (entry) => <Cves entry={entry} />, label: ({ name, patch }) => patch?.title ?? name }}
      />
    </Section>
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
      <Link key={name} to="/containers/$name" params={{ name }} className="link target wrap-anywhere">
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
