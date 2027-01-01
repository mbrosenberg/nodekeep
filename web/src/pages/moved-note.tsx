import { useOverview } from '../areas/use-overview'
import { ChangeButton } from '../ui/action'
import { Note } from '../ui/parts'

/** Says that the router has given the node another address. No name leads to it then, so no app can be opened. */
export function MovedNote() {
  const { movedSettings: settings, oldAddress } = useOverview().data?.node ?? {}
  if (!settings) return null
  return (
    <Note
      inline
      title={`The node has the address ${settings.address} now`}
      action={<ChangeButton word="Fix" subject="the address of the node" change={{ case: 'changeSettings', value: { settings } }} />}
    >
      The names at home still lead to {oldAddress}, so the apps do not open. Give the node a fixed address in your router, so that this does not happen again.
    </Note>
  )
}
