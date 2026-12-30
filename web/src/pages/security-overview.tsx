import { Link, useSearch } from '@tanstack/react-router'
import { type ListVulnerabilitiesResponse, type Patch, type ScanTarget, TargetKind, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink, Filters } from '../ui/action'
import { Chart } from '../ui/chart'
import { count, number, shortDay, sum } from '../ui/format'
import { Empty, LongName, Section } from '../ui/parts'
import { TreeMap } from '../ui/tree-map'
import { useShow } from '../ui/way-back'
import { PatchAll, PlaceAction } from './patch-button'
import { harmless, newVersionOf, reaches, reasonOf, stepFor } from './patches'
import { RiskBand, RiskMark } from './risk'
import { lookOfRisk, riskLooks } from './risk-look'
import { SecurityPage } from './security'
import type { SecurityFilter } from './security-filter'
import { packagesOf } from './security-groups'
import { CveLink, PlaceLink } from './security-links'
import { Legend, SeverityBar, SeverityLegend } from './severity'
import { totalOf } from './severity-names'

export function SecurityOverviewPage() {
  return <SecurityPage>{(data) => (data.scanTime ? <Overview data={data} /> : <Empty>Start a scan to see what this node has.</Empty>)}</SecurityPage>
}

function Overview({ data }: { data: ListVulnerabilitiesResponse }) {
  const { map } = useSearch({ from: '/security' })
  const show = useShow<{ map: true; place: string }>()
  const [worst] = data.vulnerabilities
  const place = data.targets.find((target) => target.id === worst?.target)
  return (
    <>
      <RiskBand
        risk={data.totals?.risk ?? 0}
        patched={data.totals?.patchedRisk ?? 0}
        why={
          worst && place ? (
            <>
              <CveLink id={worst.id} /> in <PlaceLink target={place} />: {reasonOf(worst, place)}
            </>
          ) : (
            'No vulnerability.'
          )
        }
        action={harmless(data.patches).length > 0 && <PatchAll subject="everywhere" patches={data.patches} />}
      >
        <Numbers data={data} />
      </RiskBand>
      <Section
        title="Where they are"
        note={<Filters filters={['List', 'Map']} chosen={map ? 1 : 0} onChoose={(index) => show({ map: index === 1 || undefined, place: undefined })} />}
        actions={map ? <Legend entries={Object.values(riskLooks)} /> : <SeverityLegend />}
      >
        {map ? <RiskMap data={data} /> : <Places data={data} />}
      </Section>
      <Section title="Over time">
        <div className="grid gap-4 md:grid-cols-2">
          <Chart title="Risk" at={shortDay} format={String} points={data.days.flatMap(({ time, risk }) => (time ? [{ time, value: risk }] : []))} />
          <Chart title="CVEs" at={shortDay} format={number} points={data.days.flatMap(({ time, vulnerabilities }) => (time ? [{ time, value: vulnerabilities }] : []))} />
        </div>
      </Section>
    </>
  )
}

function Numbers({ data }: { data: ListVulnerabilitiesResponse }) {
  const { vulnerabilities = 0, fixable = 0 } = data.totals ?? {}
  // One can have a patch in one place, and none in another one.
  const waiting = new Set(data.vulnerabilities.filter((item) => item.patchId === '').map(({ id }) => id)).size
  const attacked = data.vulnerabilities.filter((item) => item.exploited)
  const attackedIn = data.targets.filter((target) => attacked.some((item) => item.target === target.id)).map((target) => target.title)
  return (
    <div className="border-line grid grid-cols-2 border-t md:grid-cols-4">
      <Figure title="CVEs" value={vulnerabilities} text={`In ${count(data.targets.filter((target) => totalOf(target) > 0).length, 'place')}`} filter={{}} />
      <Figure title="With a patch" value={fixable} text={`${count(harmless(data.patches).length, 'patch', 'patches')} to apply`} filter={{ only: 'patch' }} />
      <Figure title="No patch yet" value={waiting} text="Nodekeep looks every day" filter={{ only: 'no-patch' }} />
      <Figure title="Attacks are known" value={new Set(attacked.map(({ id }) => id)).size} text={attackedIn.length === 0 ? 'None here' : attackedIn.length > 2 ? `In ${attackedIn.length} places` : `In ${attackedIn.join(' and ')}`} filter={{ only: 'attacked' }} bad />
    </div>
  )
}

function Figure({ title, value, text, filter, bad }: { title: string; value: number; text: string; filter: SecurityFilter; bad?: boolean }) {
  return (
    <Link to="/security/cves" search={filter} className="border-line hover:bg-raised -mb-px border-b px-6 py-3 not-first:border-l max-md:px-4 max-md:odd:border-l-0">
      <span className="text-muted block text-xs">{title}</span>
      <span className={`block font-sans text-xl font-semibold ${bad && value > 0 ? 'text-critical' : ''}`}>{number(value)}</span>
      <span className="text-muted block text-xs">{text}</span>
    </Link>
  )
}

const kinds: [TargetKind, string][] = [
  [TargetKind.NODE, 'Node'],
  [TargetKind.PLATFORM, 'Platform'],
  [TargetKind.APP, 'Apps'],
  [TargetKind.CONTAINER, 'Not managed'],
]

function Places({ data }: { data: ListVulnerabilitiesResponse }) {
  const most = Math.max(...data.targets.map(totalOf))
  return kinds.map(([kind, title]) => {
    const targets = data.targets.filter((target) => target.kind === kind).sort((a, b) => b.risk - a.risk || totalOf(b) - totalOf(a))
    if (targets.length === 0) return null
    return (
      <div key={kind}>
        <h3 className="text-muted mb-1.5 font-mono text-xs font-normal">
          {title} · {number(sum(targets.map(totalOf)))}
        </h3>
        <ul aria-label={title} className="card">
          {targets.map((target) => (
            <PlaceRow key={target.id} target={target} patches={data.patches.filter((patch) => patch.target === target.id)} most={most} />
          ))}
        </ul>
      </div>
    )
  })
}

function PlaceRow({ target, patches, most }: { target: ScanTarget; patches: Patch[]; most: number }) {
  return (
    <li className="border-line grid items-center gap-x-5 gap-y-2.5 px-4 py-2.5 not-first:border-t max-md:grid-cols-[auto_minmax(0,1fr)] md:grid-cols-[minmax(0,1.3fr)_auto_minmax(0,1.1fr)_minmax(0,0.55fr)_minmax(0,0.8fr)]">
      <span className="min-w-0 max-md:order-2">
        <PlaceLink target={target} />
        <LongName className="text-muted block">{target.image || count(target.packages, 'package')}</LongName>
      </span>
      {target.scanTime ? <RiskMark risk={target.risk} /> : <span className="text-muted size-10 text-center leading-10">?</span>}
      <span className="max-md:order-3 max-md:col-span-2">{target.scanTime ? <SeverityBar numbers={target} most={most} /> : <span className="text-muted">Not scanned</span>}</span>
      <span className="max-md:hidden">{reaches[target.reach].title}</span>
      <span className="flex flex-col items-end gap-1 max-md:order-4 max-md:col-span-2 max-md:items-start max-md:not-has-[a,button]:hidden">
        <PlaceAction quiet target={target} patches={patches} />
        <span className="text-muted text-right text-xs max-md:hidden">{noteOf(target, patches)}</span>
      </span>
    </li>
  )
}

/** Says what the button of a place brings, or why there is none. */
function noteOf(target: ScanTarget, patches: Patch[]) {
  const step = stepFor(target, patches)
  const [only, ...others] = step.patches
  if (others.length > 0) return count(step.patches.length, 'patch', 'patches')
  if (only) return only.id === target.update?.id ? newVersionOf(only) : only.title
  if (step.kind === 'scan') return ''
  if (step.kind === 'take over') return 'Nobody patches it'
  return totalOf(target) > 0 ? 'No patch yet' : 'Nothing to do'
}

/** The width of the map for a height of one. */
const shape = 1.6
/** The share of the smallest field, so that its name has space. */
const smallest = 1 / 40

function RiskMap({ data }: { data: ListVulnerabilitiesResponse }) {
  const found = data.targets.filter((target) => totalOf(target) > 0)
  const { place } = useSearch({ from: '/security' })
  const show = useShow<{ map: true; place: string }>()
  if (found.length === 0) return <Empty>No vulnerability.</Empty>
  const chosen = found.find((target) => target.id === place) ?? found.reduce((worst, target) => (target.risk > worst.risk ? target : worst))
  // The node has a hundred times more than a small image, and both have to be seen.
  const sizeOf = (target: ScanTarget) => Math.sqrt(totalOf(target))
  const least = sum(found.map(sizeOf)) * smallest
  return (
    <div className="flex flex-wrap gap-5">
      <TreeMap
        label="Map"
        shape={shape}
        fields={found.map((target) => ({
          id: target.id,
          size: Math.max(least, sizeOf(target)),
          title: target.title,
          text: count(totalOf(target), 'CVE'),
          value: target.risk,
          label: `${target.title}, risk ${target.risk}, ${count(totalOf(target), 'CVE')}`,
          look: lookOfRisk(target.risk),
        }))}
        chosen={chosen.id}
        onChoose={(id) => show({ place: id })}
      />
      <Chosen target={chosen} items={data.vulnerabilities.filter((item) => item.target === chosen.id)} patches={data.patches} />
    </div>
  )
}

function Chosen({ target, items, patches }: { target: ScanTarget; items: Vulnerability[]; patches: Patch[] }) {
  const [worst] = items
  const packages = packagesOf(items, new Map())
  return (
    <aside aria-label={target.title} className="card flex min-w-0 flex-[3_1_270px] flex-col gap-3.5 px-5 py-4 max-md:basis-full">
      <div>
        <h3 className="text-lg wrap-anywhere">{target.title}</h3>
        <LongName className="text-muted">{target.image || count(target.packages, 'package')}</LongName>
      </div>
      <p>
        <span className={`font-sans text-[40px] leading-none font-semibold ${lookOfRisk(target.risk).text}`}>{target.risk}</span>{' '}
        <span className="text-muted">{target.patchedRisk < target.risk ? `${target.patchedRisk} with all patches` : 'Patches do not lower it yet'}</span>
      </p>
      {worst && <p className="font-sans">{reasonOf(worst, target)}</p>}
      <SeverityBar numbers={target} />
      <ul className="[&>li]:border-line [&>li]:border-t">
        {packages.slice(0, 4).map(({ name, worst, items }) => (
          <li key={name} className="flex items-center gap-3 py-1.5">
            <RiskMark risk={worst.risk} />
            <span className="min-w-0 flex-1 font-semibold wrap-anywhere">{name}</span>
            <span className="text-muted whitespace-nowrap">{count(items.length, 'CVE')}</span>
          </li>
        ))}
      </ul>
      <div className="mt-auto flex flex-wrap gap-2.5">
        <PlaceAction target={target} patches={patches.filter((patch) => patch.target === target.id)} />
        <ButtonLink word="Show all" label={`Show all of ${target.title}`} to="/security/place" search={{ id: target.id }} />
      </div>
    </aside>
  )
}
