import { Link } from '@tanstack/react-router'
import { Literals } from '../ui/literals'
import { Mark } from '../ui/mark'
import { Load } from '../ui/parts'
import { Strip } from '../ui/strip'
import { useWidth } from '../ui/use-width'
import { layoutOf, type Line } from './reach-layout'
import { describe, mapOf, type ReachMap, type Stop } from './reach-map'
import { lookOfRisk } from './risk-look'
import { useFirewall } from './use-firewall'
import { useNetwork } from './use-network'
import { useGroups } from './use-people'
import { useSession } from './use-session'
import { useVpn } from './use-vpn'
import { useWorkloads } from './use-workloads'
import { useSecuritySummary } from './vulnerabilities'

/** Below this width, the picture is a list. */
const narrow = 560
/** How many apps and devices have a place of their own in the picture. */
const most = 4

/** Shows who reaches what on this node, and through what. */
export function WhoReachesWhat() {
  const [box, width] = useWidth()
  const firewall = useFirewall()
  const network = useNetwork()
  const workloads = useWorkloads()
  // The picture is of use without these as well.
  const targets = useSecuritySummary().data?.targets ?? []
  const groups = useGroups().data?.groups
  const vpn = useVpn(60).data
  const node = useSession().data?.node?.name || 'This node'
  return (
    <section aria-label="Who reaches what" className="plate @container p-4 md:px-8 md:pt-8 md:pb-0">
      <h2 aria-hidden="true" className="type-small text-bone-2 mb-5 font-medium">
        Who reaches what
      </h2>
      <div ref={box}>
        <Load from={firewall}>
          {(firewall) => (
            <Load from={network}>
              {(network) => (
                <Load from={workloads}>
                  {(workloads) => {
                    const isNarrow = width !== undefined && width < narrow
                    const map = mapOf({ firewall, network, workloads, targets, groups, vpn, node, most: isNarrow ? Infinity : most })
                    return (
                      <>
                        {width !== undefined && (isNarrow ? <List map={map} /> : <Picture map={map} width={Math.min(width, 1056)} />)}
                        <Facts map={map} />
                      </>
                    )
                  }}
                </Load>
              )}
            </Load>
          )}
        </Load>
      </div>
    </section>
  )
}

/** The color of the line to the app with the highest risk. Below 50, it is not worth one. */
const strokeOf = ({ risk = 0 }: Stop) => (risk >= 75 ? 'stroke-red' : 'stroke-orange')

function Picture({ map, width }: { map: ReachMap; width: number }) {
  const worst = (map.worst?.risk ?? 0) >= 50 ? map.worst : undefined
  const layout = layoutOf(map, width, worst)
  // Lines that go together for a while are one, so that none looks thicker.
  const drawn = (matches: (line: Line) => boolean) => layout.lines.filter(matches).map(({ path }) => path).join('')
  const look = worst ? strokeOf(worst) : 'stroke-bone-3'
  return (
    <>
      <p className="sr-only">{describe(map)}</p>
      <p aria-hidden="true" className="type-small text-bone-3 relative mb-3 h-4">
        {['From', 'Through', 'To'].map((title, index) => (
          <span key={title} className="absolute" style={{ left: (index * (width - layout.stopWidth)) / 2 }}>
            {title}
          </span>
        ))}
      </p>
      <div className="relative" style={{ width, height: layout.height }}>
        <svg aria-hidden="true" width={width} height={layout.height} fill="none" strokeWidth="1.5" className="absolute inset-0">
          <path d={drawn(({ internet, worst }) => !internet && !worst)} className="stroke-bone-3" />
          <path d={drawn(({ internet, worst }) => !internet && worst === true)} className={look} />
          {/* Where a line of the internet crosses one of home, that one makes room, so that nobody takes them for one. */}
          <path d={drawn(({ internet }) => internet === true)} className="stroke-ground-0" strokeWidth="8" />
          <path d={drawn(({ internet, worst }) => internet === true && !worst)} className="stroke-bone-3" />
          <path d={drawn(({ internet, worst }) => internet === true && worst === true)} className={look} />
        </svg>
        {layout.joint && (
          <span aria-hidden="true" className="type-small text-bone-3 absolute whitespace-nowrap" style={layout.joint}>
            as from home
          </span>
        )}
        <ul>
          {layout.stops.map(({ stop, left, top }) => (
            <li key={stop.key} className={`bg-ground-1 absolute flex items-center gap-2 rounded-sm px-3 ${stop.link ? 'hover:bg-ground-2' : ''}`} style={{ left, top, width: layout.stopWidth, height: layout.stopHeight }}>
              <span className="min-w-0 flex-1">
                <Title stop={stop} />
                <span title={stop.text.replaceAll('`', '')} className="type-small text-bone-3 block truncate">
                  <Literals small>{stop.text}</Literals>
                </span>
              </span>
              <Risk stop={stop} short={layout.stopWidth < 200} />
            </li>
          ))}
        </ul>
      </div>
    </>
  )
}

/** The name of a stop. All of the stop leads to where it does. */
function Title({ stop: { title, link } }: { stop: Stop }) {
  const look = 'type-name block truncate leading-[18px]'
  return link ? (
    <Link {...link} className={`${look} after:absolute after:inset-0 after:rounded-sm`}>
      {title}
    </Link>
  ) : (
    <span className={look}>{title}</span>
  )
}

function Risk({ stop: { risk, mark }, short }: { stop: Stop; short?: boolean }) {
  if (!risk && !mark) return null
  return (
    <span className="flex flex-none items-baseline gap-1.5">
      {mark && <Mark kind={mark} className="self-center" />}
      {risk !== undefined && (
        <>
          <span className={short ? 'sr-only' : 'type-small text-bone-3'}>Risk</span>
          <span className={`type-figure-small ${lookOfRisk(risk).text}`}>{risk}</span>
        </>
      )}
    </span>
  )
}

/** The same for a phone, where the picture has no space. */
function List({ map: { gate, targets, doors, vpn, internet } }: { map: ReachMap }) {
  const all = [...targets.map((stop) => ({ stop, through: gate })), ...doors.map((door) => ({ stop: door, through: undefined }))]
  return (
    <div className="flex flex-col gap-6">
      {[
        { title: 'From the internet', stops: all.filter(({ stop }) => stop.internet), none: internet.text === 'Anyone' ? 'Traefik, and no address' : 'Nothing' },
        { title: vpn ? 'From home and over the VPN only' : 'From home only', stops: all.filter(({ stop }) => !stop.internet), none: 'Nothing else' },
      ].map(({ title, stops, none }) => (
        <div key={title}>
          <h3 className="type-small text-bone-3 border-rule-1 border-b pb-2">{title}</h3>
          <ul className="rows">
            {stops.length === 0 && <li className="text-bone-3 py-3">{none}</li>}
            {stops.map(({ stop }) => (
              <li key={stop.key} className="relative flex min-h-11 items-center gap-4 py-2">
                <span className="min-w-0 flex-1">
                  <Title stop={stop} />
                  <span className="type-small text-bone-3 block">
                    <Literals small>{stop.text}</Literals>
                  </span>
                </span>
                <Risk stop={stop} />
              </li>
            ))}
          </ul>
        </div>
      ))}
    </div>
  )
}

const Strong = ({ children }: { children: number | string }) => <strong className="text-bone-1 font-semibold">{children}</strong>

function Facts({ map: { ports, worst, addresses } }: { map: ReachMap }) {
  const risk = worst?.risk
  return (
    <Strip
      facts={[
        addresses === 0 ? <><Strong>No</Strong> address is open to the internet</> : <><Strong>{addresses}</Strong> {addresses === 1 ? 'address is' : 'addresses are'} open to the internet</>,
        <><Strong>{ports}</Strong> {ports === 1 ? 'port is' : 'ports are'} open at home</>,
        risk && <>Risk <strong className={`font-semibold ${lookOfRisk(risk).text}`}>{risk}</strong> can be reached from {worst.internet ? 'the internet' : 'home'}</>,
      ]}
      note={risk && `${worst.title}, by ${worst.who?.replace(/^Everyone/, 'everyone')}.`}
    />
  )
}
