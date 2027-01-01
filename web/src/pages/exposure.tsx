import { Link } from '@tanstack/react-router'
import { count } from '../ui/format'
import { Load, Section } from '../ui/parts'
import { Mark } from '../ui/mark'
import { type ExposureMap, mapOf, type Place } from './exposure-map'
import { useFirewall } from './use-firewall'
import { useNetwork } from './use-network'
import { useVpn } from './use-vpn'
import { useWorkloads } from './use-workloads'
import { useSecuritySummary } from './vulnerabilities'

/** Shows what others can reach, and how far they get. */
export function Exposure() {
  const firewall = useFirewall()
  const workloads = useWorkloads()
  const security = useSecuritySummary()
  // The map is of use without these as well.
  const vpn = useVpn(60).data
  const addresses = useNetwork().data?.addresses
  return (
    <Section title="Exposure" note="Who can reach what, and how far they get">
      <Load from={firewall}>
        {(firewall) => <Load from={workloads}>{(workloads) => <Load from={security}>{({ targets }) => <Whole map={mapOf(firewall, workloads, targets, vpn, addresses)} />}</Load>}</Load>}
      </Load>
    </Section>
  )
}

function Whole({ map }: { map: ExposureMap }) {
  return (
    <>
      <Drawing map={map} />
      <List map={map} />
      {map.more > 0 && (
        <Link to="/network/addresses" className="link self-start">
          {count(map.more, 'more', 'more')}
        </Link>
      )}
    </>
  )
}

const boxHeight = 48
const row = 60
/** Left edge and width of each column, in percent. */
const columns = [
  [0, 17],
  [26, 18],
  [54, 19],
  [82, 18],
] as const

function Drawing({ map: { places, ways } }: { map: ExposureMap }) {
  const rows = Math.max(...columns.map((_, column) => places.filter((place) => place.column === column).length))
  const height = rows * row - (row - boxHeight)
  const top = new Map<string, number>()
  columns.forEach((_, column) => {
    const inColumn = places.filter((place) => place.column === column)
    inColumn.forEach((place, index) => {
      // What is behind an app is next to it. Everything else is spread over the height.
      const app = column === 3 ? top.get(`app ${place.app}`) : undefined
      top.set(place.id, app ?? (column === 2 ? index * row : ((index + 0.5) * height) / inColumn.length - boxHeight / 2))
    })
  })
  const byId = new Map(places.map((place) => [place.id, place]))
  return (
    <div className="plate p-6 max-md:hidden">
      <div className="relative" style={{ height }}>
        <svg aria-hidden="true" viewBox={`0 0 100 ${height}`} preserveAspectRatio="none" className="absolute inset-0 size-full">
          {[...ways]
            .sort((a, b) => Number(a.internet) - Number(b.internet))
            .map(({ from, to, internet }) => {
              const [start, end] = [byId.get(from), byId.get(to)]
              if (!start || !end) return null
              const x1 = columns[start.column][0] + columns[start.column][1]
              const x2 = columns[end.column][0]
              const [y1, y2] = [(top.get(from) ?? 0) + boxHeight / 2, (top.get(to) ?? 0) + boxHeight / 2]
              const bend = (x1 + x2) / 2
              return (
                <path
                  key={`${from} ${to}`}
                  d={`M${x1} ${y1}C${bend} ${y1} ${bend} ${y2} ${x2} ${y2}`}
                  fill="none"
                  className={!internet ? 'stroke-edge' : end.mark === 'wrong' ? 'stroke-red' : 'stroke-orange'}
                  strokeWidth="1.5"
                  vectorEffect="non-scaling-stroke"
                />
              )
            })}
        </svg>
        <ul>
          {places.map((place) => (
            <li key={place.id} className="absolute" style={{ top: top.get(place.id), left: `${columns[place.column][0]}%`, width: `${columns[place.column][1]}%`, height: boxHeight }}>
              <Target place={place} className="bg-ground-1 border-rule-2 flex h-full flex-col justify-center rounded-md border px-3">
                <span className="truncate font-medium">{place.title}</span>
                <State place={place} />
              </Target>
            </li>
          ))}
        </ul>
      </div>
      <p aria-hidden="true" className="text-bone-3 mt-4 flex gap-5 type-small">
        <span>
          <span className="border-orange mr-2 inline-block w-5 border-t-2 align-middle" />
          From the internet
        </span>
        <span>
          <span className="border-edge mr-2 inline-block w-5 border-t-2 align-middle" />
          {places.some((place) => place.id === 'vpn') ? 'From home and over the VPN' : 'From home'}
        </span>
      </p>
    </div>
  )
}

const State = ({ place }: { place: Place }) => (
  <span className="type-small text-bone-2 flex min-w-0 items-baseline gap-1.5">
    {place.mark !== 'none' && <Mark kind={place.mark} />}
    <span className="truncate">{place.text}</span>
  </span>
)

function Target({ place, className, children }: { place: Place; className: string; children: React.ReactNode }) {
  const look = `${className} hover:border-edge`
  if (place.app) return <Link to="/apps/$name" params={{ name: place.app }} className={look}>{children}</Link>
  if (place.host) return <Link to="/network/address" search={{ host: place.host }} className={look}>{children}</Link>
  if (place.id === 'vpn') return <Link to="/network/vpn" className={look}>{children}</Link>
  if (place.column === 1) return <Link to="/network/firewall" className={look}>{children}</Link>
  return <div className={className}>{children}</div>
}

/** The same for a phone, where a drawing has no space. */
function List({ map: { places, ways } }: { map: ExposureMap }) {
  const reached = places.filter((place) => place.column === 1 || place.column === 2)
  const vpn = places.some((place) => place.id === 'vpn')
  const internet = new Set(ways.filter((way) => way.internet).map((way) => way.to))
  return (
    <div className="flex flex-col gap-4 md:hidden">
      {[
        { title: 'From the internet', places: reached.filter((place) => internet.has(place.id)) },
        { title: vpn ? 'Only from home and over the VPN' : 'Only from home', places: reached.filter((place) => !internet.has(place.id)) },
      ].map(({ title, places }) => (
        <div key={title}>
          <h3 className="type-small text-bone-3 border-rule-1 border-b pb-2">{title}</h3>
          <ul className="rows">
            {places.length === 0 && <li className="text-bone-3 py-2.5">Nothing</li>}
            {places.map((place) => (
              <li key={place.id}>
                <Target place={place} className="flex min-h-11 items-center justify-between gap-4">
                  {place.title}
                  <State place={place} />
                </Target>
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  )
}
