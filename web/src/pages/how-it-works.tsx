import { useMutation } from '@tanstack/react-query'
import { api, messageOf } from '../api'
import type { Address } from '../gen/nodekeep/v1/network_pb'
import { Access, type DeviceCertificate } from '../gen/nodekeep/v1/route_pb'
import { Button } from '../ui/action'
import { Icon, type IconName } from '../ui/icons'
import { Note, Section } from '../ui/parts'
import { Fingerprint } from './fingerprint'
import { OtherCertificate } from './other-certificate'
import { placeOf, type RouteDraft, routeOf, titlesOf } from './routes'
import { useGroups } from './use-people'

interface HowItWorksProps {
  route: RouteDraft
  app: string
  /** The address of today, if there is one. */
  address?: Address
}

/** Shows the way from a visitor to what the address leads to, and tests the end of it. */
export function HowItWorks({ route, app, address }: HowItWorksProps) {
  const before = address?.route
  const groups = useGroups(route.access === Access.GROUPS).data?.groups
  const wanted = routeOf(route, app, before)
  const isDevice = route.target === 'device'
  // A result is about one place, and says nothing about another one.
  const place = placeOf(wanted)
  const test = useMutation({
    mutationFn: async (place: string) => ({ place, result: await api.testRoute({ host: before?.host, route: wanted }) }),
  })
  const result = test.data?.place === place ? test.data.result : undefined
  const failed = test.error && test.variables === place ? messageOf(test.error) : undefined
  const today = before && placeOf(before) === place ? address : undefined
  const known = wanted.device?.certificate
  const other = known && result?.problem && result.certificate?.certificate !== known ? result.certificate : undefined
  const why = test.isPending ? undefined : (failed ?? (result ? result.problem : today?.problem))
  // The page says at its top what to do about another certificate that Nodekeep has seen before.
  const announced = !!today?.otherCertificate && !failed && (!result || !!other)
  const port = `${route.https ? 'HTTPS' : 'HTTP'} on port ${route.port || '…'}`
  return (
    <Section title="How it works" actions={<Button word="Test" onClick={() => test.mutate(place)} disabled={test.isPending || !route.port || !(isDevice ? wanted.device?.address : wanted.container)} />}>
      <div className="card flex items-center gap-2.5 p-4 max-md:flex-col max-md:items-stretch">
        <Step icon="users" title={route.access === Access.GROUPS ? titlesOf(route.groups, groups) || 'Nobody yet' : route.access === Access.EVERYONE ? 'Everyone who has an account' : 'Everyone'}>
          {route.access === Access.PUBLIC ? 'does not have to sign in' : wanted.appSignsIn ? 'signs in to the app' : 'signs in with a passkey'}
        </Step>
        <Arrow />
        <Step icon="lock" title="Nodekeep">
          {route.access === Access.PUBLIC || wanted.appSignsIn ? 'has the certificate' : 'checks who it is, has the certificate'}
        </Step>
        <Arrow />
        <Step icon={isDevice ? 'monitor' : 'apps'} title={(isDevice ? wanted.device?.address : wanted.container) || (isDevice ? 'The device' : 'The app')} bad={!!why || announced}>
          <span role="status">{test.isPending ? 'is being asked' : announced || other ? 'shows another certificate' : why ? 'does not work' : result ? `answered with ${port}` : port}</span>
        </Step>
      </div>
      {!announced && (other && before ? <OtherCertificate route={before} known={address.deviceCertificate} other={other} /> : why && <Note title={why} />)}
      {result?.certificate && !other && <Certificate certificate={result.certificate} known={!!known} />}
      {result?.proxy && !why && <Proxy proxy={result.proxy} isDevice={isDevice} />}
    </Section>
  )
}

function Arrow() {
  return <Icon name="right" size={18} className="text-muted flex-none self-center max-md:rotate-90" />
}

function Step({ icon, title, bad = false, children }: { icon: IconName; title: string; bad?: boolean; children: React.ReactNode }) {
  return (
    <div className={`${bad ? 'border-critical bg-critical-bg' : 'border-line bg-raised'} flex min-w-0 flex-1 items-center gap-3 rounded-lg border px-3.5 py-3`}>
      <Icon name={icon} size={18} className={`flex-none ${bad ? 'text-critical' : 'text-primary'}`} />
      <span className="min-w-0">
        <span className="block break-words">{title}</span>
        <span className="text-muted block font-sans">{children}</span>
      </span>
    </div>
  )
}

/** Says how much the certificate of a device protects. */
function Certificate({ certificate, known }: { certificate: DeviceCertificate; known: boolean }) {
  return (
    <Note tone="calm" title={known ? 'Nodekeep knows the certificate of the device' : 'Nodekeep remembers this certificate when you save'}>
      <p>
        <Fingerprint of={certificate} />
      </p>
      <p>
        {certificate.eachTime
          ? 'Each visit goes only to a device that has it.'
          : 'It has no name in it, or it has ended, so Nodekeep cannot compare it at each visit. It does so every minute. In between, something else in your home network could answer in the place of the device.'}
      </p>
    </Note>
  )
}

function Proxy({ proxy, isDevice }: { proxy: string; isDevice: boolean }) {
  return (
    <p className="text-muted font-sans">
      {isDevice ? 'The device' : 'The app'} sees all visits come from <span className="text-ink font-mono">{proxy}</span>. If it has a list of trusted proxies, as Home Assistant has, add that there.
    </p>
  )
}
