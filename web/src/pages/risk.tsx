import type { ReactNode } from 'react'
import { Icon } from '../ui/icons'
import { lookOfRisk, riskLooks } from './risk-look'

/** A risk from 0 to 100, with the word for it, or only the word if there is none. */
export function RiskMark({ risk }: { risk: number }) {
  const { text, title } = lookOfRisk(risk)
  return (
    <span role="img" aria-label={`Risk ${risk} of 100`} className="inline-flex flex-none items-baseline gap-2 whitespace-nowrap">
      {risk > 0 && <span className={`type-figure-small leading-5 ${text}`}>{risk}</span>}
      <span className={risk > 0 ? 'type-small text-bone-2' : text}>{title}</span>
    </span>
  )
}

/** One large number of the risk, with its band. */
function Figure({ title, risk, plain }: { title: string; risk: number; plain?: boolean }) {
  const look = lookOfRisk(risk)
  return (
    <p className="flex flex-none flex-col gap-5">
      <span className="type-small text-bone-3">{title}</span>
      <span className={`type-figure ${plain ? '' : look.text}`}>{risk}</span>
      <span className="type-small text-bone-2">{look.title}</span>
    </p>
  )
}

const bands = [riskLooks.low, riskLooks.medium, riskLooks.high, riskLooks.critical]

/** Where a risk is between 0 and 100, and what of it stays with all patches. */
function Scale({ risk, patched }: { risk: number; patched: number }) {
  const better = patched < risk
  return (
    <div role="img" aria-label={better ? `Risk ${risk} now, ${patched} with all patches` : `Risk ${risk}`} className="type-small">
      <div className="bg-ground-3 flex h-9 gap-0.5">
        {patched > 0 && <span className={better ? 'bg-ash' : lookOfRisk(risk).bg} style={{ width: `${better ? patched : risk}%` }} />}
        {better && <span className={lookOfRisk(risk).bg} style={{ width: `${risk - patched}%` }} />}
      </div>
      <div className="text-bone-2 flex justify-between pt-1.5 pb-2">
        {[0, 25, 50, 75, 100].map((step) => (
          <span key={step} className={step === 0 || step === 100 ? '' : 'w-0 -indent-1.5'}>
            {step}
          </span>
        ))}
      </div>
      <div className="grid grid-cols-4 gap-0.5">
        {bands.map(({ title, bg }) => (
          <span key={title} className="text-bone-3">
            <span className={`block h-0.5 ${bg}`} />
            <span className="block pt-2">{title}</span>
          </span>
        ))}
      </div>
    </div>
  )
}

interface RiskBandProps {
  risk: number
  /** What stays of it with all patches. */
  patched: number
  why: ReactNode
  action?: ReactNode
  children?: ReactNode
}

/** How urgent it is, why, and what to do about it. */
export function RiskBand({ risk, patched, why, action, children }: RiskBandProps) {
  return (
    <section aria-label="Risk" className="plate p-4 md:px-8 md:pt-8 md:pb-6">
      <div className="flex flex-wrap items-center gap-x-20 gap-y-8">
        <div className="flex items-center gap-7">
          <Figure title="Risk now" risk={risk} />
          {patched < risk && (
            <>
              <Icon name="arrow" className="text-bone-3" />
              <Figure title="With all patches" risk={patched} plain />
            </>
          )}
        </div>
        <div className="min-w-0 flex-1 basis-96 max-md:basis-full">
          <Scale risk={risk} patched={patched} />
        </div>
      </div>
      <div className="border-rule-1 mt-7 flex flex-wrap items-center gap-x-8 gap-y-4 border-t pt-5">
        <p className="type-sentence text-bone-2 min-w-0 flex-1 basis-72">{why}</p>
        {action}
      </div>
      {children}
    </section>
  )
}
