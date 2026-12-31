import type { AppService } from '../gen/nodekeep/v1/app_pb'
import { Fields, SelectField, TextField, Toggle } from '../ui/form'
import type { RouteDraft } from './routes'

interface RouteFieldsProps {
  route: RouteDraft
  onChange: (route: RouteDraft) => void
  services: AppService[]
  example?: string
}

/** Where the address of an app leads to. */
export function RouteFields({ route, onChange, services, example }: RouteFieldsProps) {
  const change = (part: Partial<RouteDraft>) => onChange({ ...route, ...part })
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
      </Fields>
      <div className="card">
        <Toggle title="The container speaks HTTPS itself" text="Only a few do. Its certificate is not checked." checked={route.https} onChange={(https) => change({ https })} />
      </div>
    </>
  )
}
