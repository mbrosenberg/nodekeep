import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { ChangeButton } from '../ui/action'
import { neededOf, powerOfApp } from './offers'
import { Power } from './power'
import { CheckVersions, UpdateButton } from './update'
import { useTargetsOf } from './vulnerabilities'

/** What somebody can do with an app besides what its state calls for, in the menu of its page or its row. */
export function AppMenu({ app }: { app: Workload }) {
  const { name, title, containers } = app
  const names = containers.map(({ name }) => name)
  const targets = useTargetsOf(names)
  const power = powerOfApp(app)
  return (
    <>
      {/* What gets it to work comes first, and a newer version can wait. */}
      {neededOf(power) && <UpdateButton subject={title} workload={name} containers={names} />}
      <Power part="menu" subject={title} {...power} />
      <CheckVersions containers={names} of={title} />
      {targets.length > 0 && <ChangeButton word="Scan" subject={title} change={{ case: 'scan', value: { targets: targets.map(({ id }) => id) } }} />}
      <ChangeButton word="Back up" subject={title} change={{ case: 'backUp', value: { items: [name] } }} />
    </>
  )
}
