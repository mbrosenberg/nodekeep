import { Link, useSearch } from '@tanstack/react-router'
import { type ListVulnerabilitiesResponse, type Patch, type ScanTarget, TargetKind, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink, Filters } from '../ui/action'
import { Chart, Charts } from '../ui/chart'
import { count, number, shortDay, sum } from '../ui/format'
import { Empty, LongName, Section } from '../ui/parts'
import { RowContext } from '../ui/row-context'
import { Table } from '../ui/table'
import { TreeMap } from '../ui/tree-map'
import { useShow } from '../ui/way-back'
import { linkToPlace } from './place-link'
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
  return <SecurityPage tab="Overview">{(data) => (data.scanTime ? <Overview data={data} /> : <Empty>Start a scan to see what this node has.</Empty>)}</SecurityPage>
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
        actions={<Filters label="Show as" filters={[{ title: 'List' }, { title: 'Map' }]} chosen={map ? 1 : 0} onChoose={(index) => show({ map: index === 1 || undefined, place: undefined })} />}
        note={map ? <Legend entries={Object.values(riskLooks)} /> : <SeverityLegend />}
      >
        {map ? <RiskMap data={data} /> : <Places data={data} />}
      </Section>
      <Section title="Over time">
        <Charts>
          <Chart title="Risk" at={shortDay} format={String} points={data.days.flatMap(({ time, risk }) => (time ? [{ time, value: risk }] : []))} />
          <Chart title="CVEs" at={shortDay} format={number} points={data.days.flatMap(({ time, vulnerabilities }) => (time ? [{ time, value: vulnerabilities }] : []))} />
        </Charts>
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
    <div className="border-rule-1 mt-5 grid grid-cols-2 gap-x-6 gap-y-4 border-t pt-5 md:grid-cols-4">
      <Figure title="CVEs" value={vulnerabilities} text={`In ${count(data.targets.filter((target) => totalOf(target) > 0).length, 'place')}`} filter={{}} />
      <Figure title="With a patch" value={fixable} text={`${count(harmless(data.patches).length, 'patch', 'patches')} to apply`} filter={{ only: 'patch' }} />
      <Figure title="No patch yet" value={waiting} text="Nodekeep looks every day" filter={{ only: 'no-patch' }} />
      <Figure title="Attacks are known" value={new Set(attacked.map(({ id }) => id)).size} text={attackedIn.length === 0 ? 'None here' : attackedIn.length > 2 ? `In ${attackedIn.length} places` : `In ${attackedIn.join(' and ')}`} filter={{ only: 'attacked' }} bad />
    </div>
  )
}

function Figure({ title, value, text, filter, bad }: { title: string; value: number; text: string; filter: SecurityFilter; bad?: boolean }) {
  return (
    <Link to="/security/cves" search={filter} className="group block">
      <span className="type-small text-bone-3 group-hover:text-bone-1 block">{title}</span>
      <span className={`type-figure-small block ${bad && value > 0 ? 'text-red' : ''}`}>{number(value)}</span>
      <span className="second-line">{text}</span>
    </Link>
  )
}

const kinds: [TargetKind, string][] = [
  [TargetKind.NODE, 'Node'],
  [TargetKind.PLATFORM, 'Platform'],
  [TargetKind.APP, 'Apps'],
  [TargetKind.CONTAINER, 'Not managed'],
]

function Places({ data: { targets, patches } }: { data: ListVulnerabilitiesResponse }) {
  const patchesOf = ({ id }: ScanTarget) => patches.filter((patch) => patch.target === id)
  const groups = kinds.map(([kind, title]) => {
    const rows = targets.filter((target) => target.kind === kind).sort((a, b) => b.risk - a.risk || totalOf(b) - totalOf(a))
    return { key: title, title, note: number(sum(rows.map(totalOf))), rows }
  })
  return (
    <Table
      label="Where they are"
      rows={targets}
      groups={groups.filter(({ rows }) => rows.length > 0)}
      rowKey={({ id }) => id}
      empty="There is nothing to scan."
      columns={[
        {
          title: 'Place',
          width: 320,
          cell: (target) => (
            <>
              <PlaceLink target={target} />
              <LongName className="text-bone-3 block">{target.image || count(target.packages, 'package')}</LongName>
            </>
          ),
        },
        { title: 'Risk', stack: 'side', width: 130, cell: ({ scanTime, risk }) => (scanTime ? <RiskMark risk={risk} /> : <span className="text-bone-3">Unknown</span>) },
        { title: 'CVEs', width: 230, cell: (target) => (target.scanTime ? <SeverityBar numbers={target} /> : <span className="text-bone-3">Not scanned</span>) },
        { title: 'Reachable from', rank: 2, width: 190, cell: ({ reach }) => reaches[reach].title },
        {
          title: '',
          width: 230,
          cell: (target) => (
            <span className="flex flex-col gap-1 @max-[640px]:not-has-[a,button]:hidden @min-[640px]:items-end">
              <PlaceAction target={target} patches={patchesOf(target)} />
              <span className="type-small text-bone-3 text-right only:leading-7 @max-[640px]:hidden">{noteOf(target, patchesOf(target))}</span>
            </span>
          ),
        },
      ]}
    />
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
          color: lookOfRisk(target.risk).text,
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
    <aside aria-label={target.title} className="flex min-w-0 flex-[3_1_270px] flex-col gap-3.5 max-md:basis-full">
      <div>
        <h3 className="type-heading wrap-anywhere">{target.title}</h3>
        <LongName className="text-bone-3">{target.image || count(target.packages, 'package')}</LongName>
      </div>
      <p>
        <span className={`type-figure-medium ${lookOfRisk(target.risk).text}`}>{target.risk}</span>
        <span className="text-bone-3 ml-2">{target.patchedRisk < target.risk ? `${target.patchedRisk} with all patches` : 'Patches do not lower it yet'}</span>
      </p>
      {worst && <p>{reasonOf(worst, target)}</p>}
      <SeverityBar numbers={target} />
      <ul className="rows border-rule-1 border-y">
        {packages.slice(0, 4).map(({ name, worst, items }) => (
          <li key={name} className="flex items-baseline gap-3 py-2">
            <RiskMark risk={worst.risk} />
            <span className="min-w-0 flex-1 font-medium wrap-anywhere">{name}</span>
            <span className="text-bone-3 whitespace-nowrap">{count(items.length, 'CVE')}</span>
          </li>
        ))}
      </ul>
      <RowContext value>
        <div className="mt-auto flex flex-wrap items-center gap-2.5">
          <PlaceAction target={target} patches={patches.filter((patch) => patch.target === target.id)} />
          <ButtonLink word="Show all" label={`Show all of ${target.title}`} {...linkToPlace(target.id)} />
        </div>
      </RowContext>
    </aside>
  )
}
