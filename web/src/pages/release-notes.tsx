import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { Patch } from '../gen/nodekeep/v1/security_pb'
import { linkToPlace } from './place-link'

function Notes({ patch, children }: { patch: Patch; children: ReactNode }) {
  return (
    <a href={patch.notesUrl} target="_blank" rel="noreferrer" className="link">
      {children}
    </a>
  )
}

/** Says what to think of before a new version, or leads to what is new in it, if Nodekeep knows where that is. */
export function VersionNote({ patch }: { patch: Patch }) {
  if (patch.doubt) {
    return (
      <Link {...linkToPlace(patch.target)} className="link">
        It may be from somebody else
      </Link>
    )
  }
  if (patch.major) return <>A new first number, so read its {patch.notesUrl ? <Notes patch={patch}>release notes</Notes> : 'release notes'} first.</>
  return patch.notesUrl && <Notes patch={patch}>Release notes</Notes>
}
