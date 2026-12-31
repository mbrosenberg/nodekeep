import { Access } from '../gen/nodekeep/v1/route_pb'
import { Choice, Toggle } from '../ui/form'
import { Lines, Load, Note } from '../ui/parts'
import { GroupChoice } from './group-choice'
import { accessOptions, type RouteDraft } from './routes'
import { useGroups } from './use-people'

interface AccessFieldsProps {
  route: RouteDraft
  onChange: (route: RouteDraft) => void
  /** Whether the app has a single sign-on. */
  signOn?: boolean
}

/** Who can open an address, and from where. */
export function AccessFields({ route, onChange, signOn }: AccessFieldsProps) {
  const change = (part: Partial<RouteDraft>) => onChange({ ...route, ...part })
  const groups = useGroups(route.access === Access.GROUPS)
  return (
    <>
      <Choice label="Who can open it" options={accessOptions} value={String(route.access)} onChange={(access) => change({ access: Number(access) as Access })} />
      {route.access === Access.GROUPS && <Load from={groups}>{({ groups }) => <GroupChoice groups={groups} chosen={route.groups} onChange={(groups) => change({ groups })} />}</Load>}
      <Lines>
        <Toggle title="Reachable from the internet" text="Otherwise only from your home network and the VPN. Other apps and tunnels on this node are not at home." checked={route.internet} onChange={(internet) => change({ internet })} />
        {signOn && route.access !== Access.PUBLIC && (
          <Toggle
            title="Only the app asks for the sign-in"
            text="For programs that cannot open a page, such as the app on a phone. Nodekeep then lets everyone through to the app."
            checked={route.appSignsIn}
            onChange={(appSignsIn) => change({ appSignsIn })}
          />
        )}
      </Lines>
      {route.target === 'device' && route.internet && route.access === Access.PUBLIC && (
        <Note title="Everyone on the internet gets to this device">
          Nobody asks them for a sign-in. Most devices get few updates, and somebody who breaks into one is in your home network. Let only people with an account open it, or leave it at home and use the VPN.
        </Note>
      )}
    </>
  )
}
