const shapes = {
  /** It is fine. */
  good: <circle cx="4" cy="4" r="3" className="fill-green" />,
  /** Something better is there, such as a newer version. */
  better: <path d="M4 8.25V1M.75 4.25L4 1l3.25 3.25" className="stroke-bone-1" />,
  /** It works, but hurts if it stays like this. */
  look: <path d="M4 .5l4 7H0z" className="fill-orange" />,
  /** It does not work, or is dangerous now. */
  wrong: <rect width="8" height="8" className="fill-red" />,
  running: <circle cx="4" cy="4" r="3.25" strokeDasharray="15.3 5.12" transform="rotate(-45 4 4)" className="stroke-ice" />,
  waits: <circle cx="4" cy="4" r="3.25" strokeDasharray="1.5 1.903" className="stroke-bone-3" />,
  /** Somebody wants it to be off. */
  off: <circle cx="4" cy="4" r="3.25" className="stroke-bone-3" />,
  done: <path d="M.5 4.25L3 6.75 7.5 1.5" className="stroke-bone-2" />,
  /** There is nothing to say about it. */
  none: <path d="M1.5 4h5" className="stroke-bone-3" />,
}

export type MarkKind = keyof typeof shapes

/** The sign of a state. Its shape tells it apart too, and the word of the state always stands next to it. */
export function Mark({ kind, turning, className = '' }: { kind: MarkKind; turning?: boolean; className?: string }) {
  return (
    <svg aria-hidden="true" width="8" height="8" viewBox="0 0 8 8" fill="none" strokeWidth="1.5" className={`flex-none overflow-visible ${turning ? 'motion-safe:animate-turn' : ''} ${className}`}>
      {shapes[kind]}
    </svg>
  )
}

/** What is not as it should be, for a place that only leads to it. */
export type Warning = Extract<MarkKind, 'wrong' | 'look'>

const warnings: Record<Warning, string> = { wrong: 'something is wrong', look: 'have a look' }

/** The sign at the name of a place where something is not as it should be. Its words are only for people who cannot see it. */
export function WarningMark({ of, className }: { of?: Warning; className?: string }) {
  if (!of) return null
  return (
    <>
      <span className="sr-only"> ({warnings[of]})</span>
      <Mark kind={of} className={className} />
    </>
  )
}
