import type { DeviceCertificate } from '../gen/nodekeep/v1/route_pb'
import { LongName } from '../ui/parts'

/** What tells the certificate of a device from others. */
export function Fingerprint({ of }: { of?: DeviceCertificate }) {
  return of ? <LongName className="font-mono">{`SHA-256 ${of.fingerprint}`}</LongName> : 'None'
}
