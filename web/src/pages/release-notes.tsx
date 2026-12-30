import type { ReactNode } from 'react'
import type { Patch } from '../gen/nodekeep/v1/security_pb'

function Notes({ patch, children }: { patch: Patch; children: ReactNode }) {
  return (
    <a href={patch.notesUrl} target="_blank" rel="noreferrer" className="link">
      {children}
    </a>
  )
}

/** Leads to what is new in a version, if Nodekeep knows where that is. */
export function ReleaseNotes({ patch }: { patch: Patch }) {
  if (!patch.notesUrl) return null
  return (
    <>
      {', '}
      <Notes patch={patch}>release notes</Notes>
    </>
  )
}

/** Says what to think of before a version with a new first number. */
export function MajorNote({ patch }: { patch: Patch }) {
  return <>A new first number, so read its {patch.notesUrl ? <Notes patch={patch}>release notes</Notes> : 'release notes'} first</>
}
