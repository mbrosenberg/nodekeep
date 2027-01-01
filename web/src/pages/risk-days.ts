import { type Timestamp, timestampFromMs, timestampMs } from '@bufbuild/protobuf/wkt'
import type { SecurityDay } from '../gen/nodekeep/v1/security_pb'
import { count, isToday, shortDay } from '../ui/format'
import type { Step } from '../ui/step-chart'

const day = 86_400_000

/** What has changed the risk on a day. Nobody knows that of every day. */
function causeOf({ found, patched, risk }: Pick<SecurityDay, 'found' | 'patched' | 'risk'>, before = risk): Step['event'] {
  if (risk > before) return found ? { code: found, text: ' found' } : undefined
  if (risk === before || patched.length === 0) return
  const [only = '', ...others] = patched
  // A version such as "Photos 2.4.1" is a patch itself, and a package gets one.
  return { text: others.length > 0 ? `${patched.length} patches applied` : `${only} ${/ v?\d/.test(only) ? 'applied' : 'patched'}` }
}

/** The steps of the risk within the last days, with what was before them at the beginning. This day begins to count with its scan. */
export function riskDays(all: SecurityDay[], length: number, scanned?: Timestamp, now = Date.now()) {
  const known = all.flatMap((entry) => (entry.time ? [{ ...entry, time: entry.time, at: timestampMs(scanned && isToday(entry.time) && isToday(scanned) ? scanned : entry.time) }] : []))
  const start = now - length * day
  const first = Math.max(0, known.findLastIndex(({ at }) => at <= start))
  const shown = known.slice(first)
  const from = Math.max(start, shown[0]?.at ?? start)
  const steps = shown.map((entry, index): Step => {
    const { at, time, risk, vulnerabilities } = entry
    const name = isToday(time) ? 'Today' : shortDay(time)
    // Of what was there before, only the part from the beginning is in sight.
    return { at, value: risk, day: at < from ? shortDay(timestampFromMs(from)) : name, detail: `${name}: risk ${risk}, ${count(vulnerabilities, 'CVE')}`, event: causeOf(entry, shown[index - 1]?.risk) }
  })
  return { from, to: Math.max(now, steps.at(-1)?.at ?? now), steps }
}
