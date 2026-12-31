import type { DeviceCertificate, Route } from '../gen/nodekeep/v1/route_pb'
import { ChangeButton } from '../ui/action'
import { Facts, Note } from '../ui/parts'
import { Fingerprint } from './fingerprint'
import { acceptOf } from './routes'

/** What to do about a device that shows another certificate than before. */
export function OtherCertificate({ route, known, other }: { route: Route; known?: DeviceCertificate; other: DeviceCertificate }) {
  return (
    <Note title="The device shows another certificate" action={<ChangeButton word="Accept" subject="the certificate" change={acceptOf(route, other)} />}>
      <p className="mb-3">Nodekeep leads nobody there any more. If you have renewed the certificate, or installed the device anew, accept this one. Otherwise, something else may answer in its place.</p>
      <Facts
        facts={[
          ['Before', <Fingerprint key="before" of={known} />],
          ['Now', <Fingerprint key="now" of={other} />],
        ]}
      />
    </Note>
  )
}
