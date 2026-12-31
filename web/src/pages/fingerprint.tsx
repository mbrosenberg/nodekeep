import { Fragment } from 'react'
import type { DeviceCertificate } from '../gen/nodekeep/v1/route_pb'

/** What tells the certificate of a device from others. A line breaks only between two bytes. */
export function Fingerprint({ of }: { of?: DeviceCertificate }) {
  if (!of) return 'None'
  return (
    <span className="font-mono">
      SHA-256{' '}
      {of.fingerprint.split(/(?<=:)/).map((byte, index) => (
        <Fragment key={index}>
          {byte}
          <wbr />
        </Fragment>
      ))}
    </span>
  )
}
