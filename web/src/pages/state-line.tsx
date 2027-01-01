import type { Patch } from '../gen/nodekeep/v1/security_pb'
import { Mark, type MarkKind } from '../ui/mark'
import { newVersionOf } from './patches'

interface StateLineProps {
  mark: MarkKind
  /** How it is if it does not simply run, and since when. */
  text: string
  more?: string
  version?: string
  /** Since when it has the version, such as "12 Dec". */
  since?: string
  /** A run changes it now, and tells itself how it is. */
  isLive: boolean
  /** The newer version that is there. */
  update?: Patch
}

/** Says below the name of an app or a container with which version it runs since when, and which one is there. */
export function StateLine({ mark, text, more, version, since, isLive, update }: StateLineProps) {
  const time = since ? ` since ${since}` : ''
  if (isLive) return version && <span className="text-bone-3 max-md:pl-4">{mark === 'off' ? 'It has' : 'Runs with'} {version}{time}.</span>
  return (
    <>
      <span className="inline-flex min-w-0 items-baseline gap-2">
        <Mark kind={mark} />
        <span className="min-w-0">
          {mark === 'good' ? (
            <>
              <span className="text-bone-1 font-medium">{version ? `Runs with ${version}` : 'Runs'}</span>
              {time}.
            </>
          ) : (
            <>
              <span className="text-bone-1 inline-block font-medium first-letter:uppercase">{text}</span>
              {more ? ` ${more}.` : '.'} {version && <span className="text-bone-3">It has {version}{time}.</span>}
            </>
          )}
        </span>
      </span>
      {update && (
        <span className="inline-flex items-baseline gap-2">
          <Mark kind={update.doubt ? 'wrong' : 'better'} />
          <span className="text-bone-1">{newVersionOf(update)}.</span>
        </span>
      )}
    </>
  )
}
