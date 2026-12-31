import type { AppService } from '../gen/nodekeep/v1/app_pb'
import { Access } from '../gen/nodekeep/v1/route_pb'
import { Fields, SelectField, TextField, Toggle } from '../ui/form'
import { Load } from '../ui/parts'
import { GroupChoice } from './group-choice'
import { accessOptions, type RouteDraft } from './routes'
import { useGroups } from './use-people'

interface RouteFieldsProps {
  route: RouteDraft
  onChange: (route: RouteDraft) => void
  services: AppService[]
  example?: string
  /** Whether the app has a single sign-on. */
  signOn?: boolean
}

/** Where an address leads to, and who can open it. */
export function RouteFields({ route, onChange, services, example, signOn }: RouteFieldsProps) {
  const change = (part: Partial<RouteDraft>) => onChange({ ...route, ...part })
  const groups = useGroups(route.access === Access.GROUPS)
  return (
    <>
      <Fields>
        <TextField title="Address" value={route.host} onChange={(host) => change({ host })} placeholder={example} required />
        <SelectField
          title="Container"
          value={route.container}
          onChange={(container) => change({ container, port: String(services.find((service) => service.container === container)?.ports[0] ?? route.port) })}
          options={services.map((service) => [service.container, service.container])}
        />
        <TextField title="Port in the container" numeric value={route.port} onChange={(port) => change({ port: port.replace(/\D/g, '') })} required />
        <SelectField title="Who can open it" value={String(route.access)} onChange={(access) => change({ access: Number(access) as Access })} options={accessOptions} />
      </Fields>
      {route.access === Access.GROUPS && <Load from={groups}>{({ groups }) => <GroupChoice groups={groups} chosen={route.groups} onChange={(groups) => change({ groups })} />}</Load>}
      <div className="card">
        <Toggle title="Reachable from the internet" text="Otherwise only from your home network and the VPN. Other apps and tunnels on this node are not at home." checked={route.internet} onChange={(internet) => change({ internet })} />
        {signOn && route.access !== Access.PUBLIC && (
          <Toggle
            title="Only the app asks for the sign-in"
            text="For programs that cannot open a page, such as the app on a phone. Nodekeep then lets everyone through to the app."
            checked={route.appSignsIn}
            onChange={(appSignsIn) => change({ appSignsIn })}
          />
        )}
        <Toggle title="The container speaks HTTPS itself" text="Only a few do. Its certificate is not checked." checked={route.https} onChange={(https) => change({ https })} />
      </div>
    </>
  )
}
