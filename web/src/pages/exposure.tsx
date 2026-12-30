import { Link } from '@tanstack/react-router'
import { count } from '../ui/format'
import { Load, Section, type Tone } from '../ui/parts'
import { type ExposureMap, mapOf, type Place } from './exposure-map'
import { useFirewall } from './use-firewall'
import { useNetwork } from './use-network'
import { useWorkloads } from './use-workloads'
import { useSecurity } from './vulnerabilities'

/** Shows what others can reach, and how far they get. */
export function Exposure() {
  const network = useNetwork().data
  const workloads = useWorkloads().data
  const security = useSecurity().data
  return (
    <Section title="Exposure" note="Who can reach what, and how far they get">
      <Load from={useFirewall()}>
        {(firewall) => {
          if (!network || !workloads || !security) return <p className="card text-muted px-4 py-3">Loading</p>
          const map = mapOf(firewall, network, workloads, security.targets)
          return (
            <>
              <Drawing map={map} />
              <List map={map} />
              {map.more > 0 && (
                <Link to="/routing" className="link self-start">
                  {count(map.more, 'more app')}
                </Link>
              )}
            </>
          )
        }}
      </Load>
    </Section>
  )
}

const boxes: Partial<Record<Tone, string>> = { critical: 'border-critical bg-critical-bg', high: 'border-high bg-high-bg' }
const texts: Partial<Record<Tone, string>> = { critical: 'text-critical', high: 'text-high' }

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
    <div className="card px-5 py-5 max-md:hidden">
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
                  className={!internet ? 'stroke-line' : (byId.get(to)?.tone ?? 'muted') === 'critical' ? 'stroke-critical' : 'stroke-high'}
                  strokeWidth={internet ? 2 : 1.5}
                  vectorEffect="non-scaling-stroke"
                />
              )
            })}
        </svg>
        <ul>
          {places.map((place) => (
            <li key={place.id} className="absolute" style={{ top: top.get(place.id), left: `${columns[place.column][0]}%`, width: `${columns[place.column][1]}%`, height: boxHeight }}>
              <Target place={place} className={`flex h-full flex-col justify-center rounded-lg border px-3 ${boxes[place.tone] ?? 'border-line bg-raised'}`}>
                <span className="truncate font-semibold">{place.title}</span>
                <span className={`truncate text-xs ${texts[place.tone] ?? 'text-muted'}`}>{place.text}</span>
              </Target>
            </li>
          ))}
        </ul>
      </div>
      <p aria-hidden="true" className="text-muted mt-4 flex gap-5 text-xs">
        <span>
          <span className="border-high mr-2 inline-block w-5 border-t-2 align-middle" />
          From the internet
        </span>
        <span>
          <span className="border-line mr-2 inline-block w-5 border-t-2 align-middle" />
          From home
        </span>
      </p>
    </div>
  )
}

function Target({ place, className, children }: { place: Place; className: string; children: React.ReactNode }) {
  const look = `${className} hover:border-muted`
  if (place.app) return <Link to="/apps/$name" params={{ name: place.app }} className={look}>{children}</Link>
  if (place.column === 1) return <Link to="/firewall" className={look}>{children}</Link>
  return <div className={className}>{children}</div>
}

/** The same for a phone, where a drawing has no space. */
function List({ map: { places, ways } }: { map: ExposureMap }) {
  const reached = places.filter((place) => place.column === 1 || place.column === 2)
  const internet = new Set(ways.filter((way) => way.internet).map((way) => way.to))
  return (
    <div className="flex flex-col gap-4 md:hidden">
      {[
        { title: 'From the internet', places: reached.filter((place) => internet.has(place.id)) },
        { title: 'Only from home', places: reached.filter((place) => !internet.has(place.id)) },
      ].map(({ title, places }) => (
        <div key={title}>
          <h3 className="text-muted mb-1.5 font-mono text-xs font-normal">{title}</h3>
          <ul className="card">
            {places.length === 0 && <li className="text-muted px-4 py-2.5 font-sans">Nothing</li>}
            {places.map((place) => (
              <li key={place.id} className="border-line not-first:border-t">
                <Target place={place} className="flex min-h-11 items-center justify-between gap-4 px-4">
                  {place.title}
                  <span className={texts[place.tone] ?? 'text-muted'}>{place.text}</span>
                </Target>
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  )
}
