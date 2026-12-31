import { Fields, TextField, Toggle } from '../ui/form'
import type { RouteDraft } from './routes'

interface DeviceFieldsProps {
  route: RouteDraft
  onChange: (route: RouteDraft) => void
  domain: string
}

/** Where the address of a device leads to. */
export function DeviceFields({ route, onChange, domain }: DeviceFieldsProps) {
  const change = (part: Partial<RouteDraft>) => onChange({ ...route, ...part })
  return (
    <>
      <Fields>
        <TextField title="Address" value={route.host} onChange={(host) => change({ host })} placeholder={`nas.${domain}`} required />
        <TextField title="IP address of the device" value={route.device} onChange={(device) => change({ device })} placeholder="192.168.1.30" hint="Give it a fixed one in your router." required />
        <TextField title="Port" numeric value={route.port} onChange={(port) => change({ port: port.replace(/\D/g, '') })} required />
        <TextField title="Name" value={route.title} onChange={(title) => change({ title })} placeholder={route.host.split('.')[0]} hint="On the page with your apps." />
      </Fields>
      <div className="card">
        <Toggle title="The device speaks HTTPS itself" text="It has a certificate of its own. Nodekeep remembers it, and tells you if it changes." checked={route.https} onChange={(https) => change({ https })} />
      </div>
    </>
  )
}
