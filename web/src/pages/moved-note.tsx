import { ChangeButton } from '../ui/action'
import { Note } from '../ui/parts'
import { useNetwork } from './use-network'

/** Says that the router has given the node another address. No name leads to it then, so no app can be opened. */
export function MovedNote() {
  const { address, settings } = useNetwork().data ?? {}
  if (!settings || !address || address === settings.address) return null
  return (
    <Note
      title={`The node has the address ${address} now`}
      action={<ChangeButton word="Fix" subject="the address of the node" change={{ case: 'changeSettings', value: { settings: { ...settings, address } } }} />}
    >
      The names at home still lead to {settings.address}, so the apps do not open. Give the node a fixed address in your router, so that this does not happen again.
    </Note>
  )
}
