import type { ReactNode } from 'react'
import type { ListVulnerabilitiesResponse } from '../gen/nodekeep/v1/security_pb'
import { count } from '../ui/format'
import { Icon } from '../ui/icons'
import { Mark } from '../ui/mark'
import { Scale } from '../ui/scale'
import { Strip } from '../ui/strip'
import { lookOfRisk, markOfRisk, riskLooks } from './risk-look'
import { riskSegments, riskSentence } from './risk-steps'

/** A risk from 0 to 100, with the word for it, or only the word if there is none. A large one stands on its own. */
export function RiskMark({ risk, large, bare }: { risk: number; large?: boolean; /** Only the number, also if that is zero. */ bare?: boolean }) {
  const { text, title } = lookOfRisk(risk)
  return (
    <span role="img" aria-label={`Risk ${risk} of 100`} className="inline-flex flex-none items-baseline gap-2 whitespace-nowrap">
      {(risk > 0 || bare) && <span className={`${large ? 'type-figure-medium' : 'type-figure-small leading-[15px]'} ${text}`}>{risk}</span>}
      {!bare && <span className={risk > 0 ? 'type-small text-bone-2' : text}>{title}</span>}
    </span>
  )
}

/** Says in a few words how high the risk is, and how many vulnerabilities there are. */
export const RiskFact = ({ risk, cves }: { risk: number; cves: number }) => (
  <>
    Risk <span className={lookOfRisk(risk).text}>{risk}</span>, {count(cves, 'CVE')}
  </>
)

/** One large number of the risk, with its band. */
function Figure({ title, risk, plain }: { title: string; risk: number; plain?: boolean }) {
  const look = lookOfRisk(risk)
  const mark = markOfRisk(risk)
  return (
    <p className="flex flex-none flex-col gap-5">
      <span className="type-small text-bone-3">{title}</span>
      <span className={`type-figure ${plain ? '' : look.text}`}>{risk}</span>
      <span className="type-small text-bone-2 flex items-center gap-2">
        {mark && !plain && <Mark kind={mark} />}
        {look.title}
      </span>
    </p>
  )
}

const bands = [
  { ...riskLooks.low, to: 25 },
  { ...riskLooks.medium, to: 50 },
  { ...riskLooks.high, to: 75 },
  { ...riskLooks.critical, to: 100 },
]

interface RiskPlateProps {
  /** What the risk is made of. */
  of: Pick<ListVulnerabilitiesResponse, 'targets' | 'vulnerabilities' | 'patches'>
  risk: number
  /** What stays of it with all patches. */
  patched: number
  facts: ReactNode[]
  /** What is the worst, and why. */
  note?: ReactNode
}

/** How urgent it is, and what each patch takes away from that. */
export function RiskPlate({ of, risk, patched, facts, note }: RiskPlateProps) {
  const segments = riskSegments(of, risk)
  const isBetter = patched < risk
  return (
    <section aria-label="Risk" className="plate @container px-4 pt-6 md:px-8 md:pt-8">
      <div className="flex flex-col gap-y-8 @min-[800px]:flex-row">
        <div className="flex flex-none items-center gap-7 @min-[800px]:w-81 @min-[800px]:items-start">
          <Figure title="Risk now" risk={risk} />
          {isBetter && (
            <>
              <Icon name="arrow" size={20} className="text-bone-3 @min-[800px]:mt-16.5" />
              <Figure title="With all patches" risk={patched} plain />
            </>
          )}
        </div>
        <div className="flex min-w-0 flex-1 flex-col gap-2 @min-[800px]:ml-8">
          <p className="type-small text-bone-3">{isBetter ? 'What each patch takes away' : 'Where that is between 0 and 100'}</p>
          <div className="mt-auto">
            <Scale label={riskSentence(segments, risk)} total={100} segments={segments} bands={bands} />
          </div>
        </div>
      </div>
      <Strip facts={facts} note={note} />
    </section>
  )
}
