import { type HealthProblem, HealthProblemKind } from '../gen/nodekeep/v1/node_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { Note } from '../ui/parts'
import { looks } from './health'
import { ServicePower } from './service-power'
import { useBackups } from './use-backups'
import { useHealth } from './use-health'
import { useServices } from './use-node'
import { useStorage } from './use-storage'

export const CleanUpNode = () => <ChangeButton word="Clean up" subject="the node" change={{ case: 'cleanUp', value: {} }} />

/** Says what is wrong with the node itself, while that is so. */
export function HealthNotes() {
  return useHealth().data?.problems.map((problem) => (
    <Note key={`${problem.kind} ${problem.title}`} mark={looks[problem.kind].mark} title={problem.title} action={<Help problem={problem} />}>
      {problem.text}
    </Note>
  ))
}

/** The buttons that help with a problem. */
function Help({ problem: { kind, title, subjects } }: { problem: HealthProblem }) {
  const [service, ...others] = kind === HealthProblemKind.SERVICES ? subjects : []
  if (kind === HealthProblemKind.POWER) return null // Only somebody at the node can help.
  if (service && others.length === 0) return <ServiceHelp name={service} />
  const [disk] = kind === HealthProblemKind.DISK_FAILS || kind === HealthProblemKind.DISK_WEAK ? subjects : []
  if (disk) return <ButtonLink word="Move data" label={`Move data: ${title}`} to="/storage/move" search={{ disk }} />
  return (
    <>
      {kind === HealthProblemKind.DISK_FAILS && <BackUp />}
      {kind === HealthProblemKind.DISK_FULL && subjects.includes('/') && <MakeSpace />}
      <ButtonLink word="Show" label={`Show: ${title}`} {...looks[kind].link} />
    </>
  )
}

/** Saves everything, or finds a place for that. */
export function BackUp() {
  const backups = useBackups().data
  if (!backups) return null
  if (!backups.target) return <ButtonLink word="Add place" label="Add a place for backups" to="/backups" />
  return <ChangeButton word="Back up" subject="everything" change={{ case: 'backUp', value: {} }} />
}

/** What nobody needs any more is only on the disk of Debian. */
function MakeSpace() {
  const removable = useStorage().data?.removable ?? []
  return removable.length > 0 && <CleanUpNode />
}

function ServiceHelp({ name }: { name: string }) {
  const service = useServices().data?.services.find((service) => service.name === name)
  return (
    <>
      {service && <ServicePower service={service} />}
      <ButtonLink word="Show" label={`Show ${name}`} to="/nodes/services/$name" params={{ name }} />
    </>
  )
}
