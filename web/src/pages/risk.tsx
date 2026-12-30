import type { ReactNode } from 'react'
import { lookOfRisk } from './risk-look'

const radius = 16
const around = 2 * Math.PI * radius

/** A risk from 0 to 100, as a ring around the number. */
export function RiskMark({ risk }: { risk: number }) {
  return (
    <svg role="img" aria-label={`Risk ${risk} of 100`} viewBox="0 0 40 40" className="size-10 flex-none">
      <circle cx="20" cy="20" r={radius} fill="none" strokeWidth="3.5" className="stroke-line" />
      <circle cx="20" cy="20" r={radius} fill="none" strokeWidth="3.5" strokeDasharray={`${(around * risk) / 100} ${around}`} transform="rotate(-90 20 20)" className={lookOfRisk(risk).stroke} />
      <text x="20" y="24.5" textAnchor="middle" className="fill-ink text-[13px] font-semibold">
        {risk}
      </text>
    </svg>
  )
}

/** Where a risk is between 0 and 100, and where it would be with all patches. */
function Scale({ risk, patched }: { risk: number; patched: number }) {
  const better = patched < risk
  // The words stand next to the mark of the patches, on the side that has more space.
  const left = patched >= 45
  const both = risk - patched >= (left ? 14 : 50)
  return (
    <div role="img" aria-label={better ? `Risk ${risk} now, ${patched} with all patches` : `Risk ${risk}`} className="relative py-6 text-xs">
      <div className="bg-soft relative h-3 overflow-hidden rounded-md">
        <span className={`absolute inset-y-0 left-0 ${lookOfRisk(risk).bg}`} style={{ width: `${risk}%` }} />
        {better && (
          <span className="bg-surface absolute inset-y-0 left-0" style={{ width: `${patched}%` }}>
            <span className={`absolute inset-0 opacity-55 ${lookOfRisk(patched).bg}`} />
          </span>
        )}
        {[25, 50, 75].map((step) => (
          <span key={step} className="bg-surface absolute inset-y-0 w-0.5" style={{ left: `${step}%` }} />
        ))}
      </div>
      {better && (
        <span className="border-ink absolute top-0 h-10 border-l-2" style={{ left: `${patched}%` }}>
          <span className={`absolute top-0 whitespace-nowrap ${left ? 'right-2' : 'left-2'}`}>{patched} with all patches</span>
        </span>
      )}
      {(both || !better) && risk > 0 && (
        <span className={`absolute top-0 font-semibold whitespace-nowrap ${lookOfRisk(risk).text}`} style={risk > 15 ? { right: `${100 - risk}%` } : { left: `${risk}%` }}>
          {risk} now
        </span>
      )}
      <span className="text-muted absolute bottom-0 left-0">0</span>
      <span className="text-muted absolute right-0 bottom-0">100</span>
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
    <section aria-label="Risk" className="card">
      <div className="flex flex-wrap items-center gap-x-8 gap-y-3 px-6 py-5 max-md:px-4">
        <p className="flex-none">
          <span className="text-muted block text-xs">Risk</span>
          <span className={`font-sans text-[56px] leading-none font-semibold tracking-tight ${lookOfRisk(risk).text}`}>{risk}</span>
          <span className="text-muted"> of 100</span>
        </p>
        <div className="min-w-0 flex-1 basis-96 max-md:basis-full">
          <Scale risk={risk} patched={patched} />
          <p className="mt-1.5 font-sans text-sm">{why}</p>
        </div>
        {action}
      </div>
      {children}
    </section>
  )
}
