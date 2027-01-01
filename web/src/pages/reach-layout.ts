import type { Door, ReachMap, Stop } from './reach-map'

const height = 44
/** From one row to the next. */
const pitch = 56
/** Where two lines pass the same stop, they lie so far apart. */
const lane = 10

export interface Placed {
  stop: Stop
  left: number
  top: number
}

export interface Line {
  path: string
  /** Whether it comes from the internet. */
  internet?: boolean
  /** Whether it leads to the worst app. */
  worst?: boolean
}

export interface Layout {
  stops: Placed[]
  lines: Line[]
  width: number
  height: number
  stopWidth: number
  stopHeight: number
  /** Where the line of the VPN joins that of home, if there is space to say it. */
  joint?: { left: number; top: number }
}

/**
 * Finds a place for each stop, and a way for each line. Home is the axis: it leads straight through
 * the gate, and from there to everything with an address. The internet takes a way of its own, above
 * the one of home. What is not behind the gate comes below it.
 */
export function layoutOf({ internet, home, vpn, gate, targets, doors, node }: ReachMap, width: number, worst?: Stop): Layout {
  const stopWidth = Math.floor(Math.min(224, (width - 144) / 3))
  const columns = [0, (width - stopWidth) / 2, width - stopWidth] as const
  const gap = columns[1] - stopWidth
  const near = (distance: number) => Math.round(distance * Math.min(1, gap / 192))
  const middle = (row: number) => row * pitch + height / 2

  const axis = Math.max(1, Math.floor((targets.length - 1) / 2))
  const first = Math.max(targets.length, axis + (vpn ? 2 : 1))
  const toNode = doors.filter(({ to }) => to === 'node').length
  const nodeRow = first + (toNode - 1) / 2

  const stops: Placed[] = []
  const place = (stop: Stop, column: 0 | 1 | 2, row: number) => stops.push({ stop, left: columns[column], top: row * pitch })
  place(internet, 0, 0)
  place(home, 0, axis)
  if (vpn) place(vpn, 0, axis + 1)
  place(gate, 1, axis)
  targets.forEach((target, row) => place(target, 2, row))
  doors.forEach((door, index) => {
    place(door, 1, first + index)
    if (door.to !== 'node') place(door.to, 2, first + index)
  })
  if (toNode > 0) place(node, 2, nodeRow)

  const [leftOut, gateIn, gateOut, rightIn] = [stopWidth, columns[1], columns[1] + stopWidth, columns[2]]
  const turns = { vpn: leftOut + near(40), doors: gateIn - near(56), internet: gateIn - near(24), out: gateOut + near(24), node: gateOut + near(40), targets: rightIn - near(40) }
  const [top, main] = [middle(0), middle(axis)]
  const above = main - lane
  const lines: Line[] = []
  const draw = (path: string, line: Omit<Line, 'path'> = {}) => lines.push({ path, ...line })
  const isWorst = (stop?: Stop) => stop !== undefined && stop.key === worst?.key
  const comesFromOutside = gate.internet && worst?.internet

  if (gate.open) draw(`M${leftOut} ${main}H${gateIn}`, { worst: worst !== undefined && !comesFromOutside })
  else if (doors.length > 0) draw(`M${leftOut} ${main}H${turns.doors}`)
  if (vpn && (gate.open || doors.length > 0)) draw(`M${leftOut} ${middle(axis + 1)}H${turns.vpn}V${main}`)
  const isAlone = (door: Door) => door.to !== 'node' || toNode === 1
  doors.forEach((door, index) => {
    const y = middle(first + index)
    draw(`M${turns.doors} ${main}V${y}H${gateIn}`)
    if (door.internet) draw(`M${leftOut} ${top}H${turns.internet}V${y - lane}H${gateIn}`, { internet: true })
    draw(isAlone(door) ? `M${gateOut} ${y}H${rightIn}` : `M${gateOut} ${y}H${turns.node}V${middle(nodeRow)}H${rightIn}`)
  })
  targets.forEach((target, row) => {
    // Both lines lead to it, and that of home arrives below the other one.
    const y = middle(row) + (target.internet && gate.internet ? lane : 0)
    draw(y === main ? `M${gateOut} ${main}H${rightIn}` : `M${gateOut} ${main}H${turns.targets}V${y}H${rightIn}`, { worst: isWorst(target) && !comesFromOutside })
    if (target.internet && gate.internet) draw(`M${gateOut} ${above}H${turns.out}V${middle(row)}H${rightIn}`, { internet: true, worst: isWorst(target) })
  })
  if (gate.internet) draw(`M${leftOut} ${top}H${turns.internet}V${above}H${gateIn}`, { internet: true, worst: comesFromOutside })

  const rows = Math.max(axis + (vpn ? 2 : 1), targets.length, doors.length > 0 ? first + doors.length : 0)
  return {
    stops,
    lines,
    width,
    height: rows * pitch - (pitch - height),
    stopWidth,
    stopHeight: height,
    joint: vpn && gap >= 180 ? { left: turns.vpn + 10, top: main + pitch / 2 - 8 } : undefined,
  }
}
