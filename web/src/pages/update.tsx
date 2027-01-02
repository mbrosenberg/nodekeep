import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { Line } from '../ui/parts'
import { linkToPlace } from './place-link'
import { updatable } from './offers'
import { newest } from './patches'
import { VersionNote } from './release-notes'
import { newestVersionOf } from './versions'
import { useSecuritySummary, useTargetsOf } from './vulnerabilities'

interface NewestVersionProps {
  workload: string
  container: string
  /** Does not say when somebody has looked. */
  brief?: boolean
  /** The next version of a database, if its page says what to think of before. */
  newer?: string
}

/** Says whether a container has the newest version, or why nobody knows that. */
export function NewestVersion({ workload, container, brief, newer }: NewestVersionProps) {
  const [target] = useTargetsOf([container])
  const known = target && newestVersionOf(target, workload, { brief, newer })
  if (!known) return null
  const { update } = target
  const noted = update && (update.doubt || update.major || update.notesUrl)
  if (brief) {
    const { title, text, mark } = known
    const note = noted && <VersionNote patch={update} />
    return (
      <>
        {mark === 'good' || mark === 'none' ? (
          title
        ) : (
          <Line mark={mark} className="text-bone-1 gap-1.5!">
            {title}
            {note && !text && <>. {note}</>}
          </Line>
        )}
        {text && (
          <span className="block">
            {text} {note}
          </span>
        )}
      </>
    )
  }
  return (
    <span className="block">
      <Line mark={known.mark}>{known.title}</Line>
      <span className="second-line">
        {known.text}
        {noted && (
          <>
            {known.text && !known.text.endsWith('.') && '.'} <VersionNote patch={update} />
          </>
        )}
      </span>
    </span>
  )
}

/** Leads to what somebody can do about the version of a container, such as to move its data to a newer one. */
export function ChangeVersion({ workload, container }: { workload: string; container: string }) {
  const [target] = useTargetsOf([container])
  switch (target && newestVersionOf(target, workload)?.remedy) {
    case 'token':
      return <ButtonLink word="Change" label={`Change the access to GitHub for ${container}`} to="/settings/github" />
    case 'tag':
      return <ButtonLink word="Change" label={`Change the version of ${container}`} to="/containers/$name/version" params={{ name: container }} />
    case 'database':
      return <ButtonLink word="Update" label={`Update the database ${container}`} to="/apps/$name/database" params={{ name: workload }} search={{ container }} />
    default:
      return null
  }
}

/** Asks the registries at once whether there is a newer version. Without containers, of everything. */
export function CheckVersions({ containers, of }: { containers?: string[]; of?: string }) {
  const targets = useTargetsOf(containers ?? []).map((target) => target.id)
  if (containers && targets.length === 0) return null
  return <ChangeButton word="Check" subject={of ? `${of} for new versions` : 'for new versions'} change={{ case: 'scan', value: { targets, versionsOnly: true } }} />
}

/** Gives all of some workloads that run the newer versions of their images, if there are at least two. */
export function UpdateAll({ workloads }: { workloads: Workload[] }) {
  const names = updatable(workloads, useSecuritySummary().data?.targets ?? []).map(({ name }) => name)
  if (names.length < 2) return null
  return <ChangeButton word="Update all" subject="with a newer version" change={{ case: 'updateWorkloads', value: { names } }} />
}

interface UpdateButtonProps {
  /** What it is about, as the user knows it. */
  subject: string
  workload: string
  containers: string[]
  /** The only service of the workload that gets a newer version. */
  service?: string
}

/** Gives an app or a service the newer versions of its images, if there are any. */
export function UpdateButton({ subject, workload, containers, service }: UpdateButtonProps) {
  const updates = useTargetsOf(containers).flatMap(({ update }) => update ?? [])
  const doubted = updates.find((patch) => patch.doubt)
  if (updates.length === 0) return null
  // The page about the image says what to think of before.
  if (doubted && newest(updates).length === 0) return <ButtonLink word="Show" label={`Show the new version of ${subject}`} {...linkToPlace(doubted.target)} />
  return <ChangeButton word="Update" subject={subject} change={{ case: 'setAppVersion', value: { app: workload, service } }} />
}
