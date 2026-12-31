import { type Device, Origin, type Person } from '../gen/nodekeep/v1/people_pb'
import { Actions, ChangeButton } from '../ui/action'
import { count, dayInText, dayOf, when } from '../ui/format'
import { Note, Section, Table } from '../ui/parts'

const origins: Record<Origin, { title: string; text: string }> = {
  [Origin.UNSPECIFIED]: { title: '', text: '' },
  [Origin.HOME]: { title: 'Home', text: 'at home' },
  [Origin.VPN]: { title: 'VPN', text: 'over the VPN' },
  [Origin.INTERNET]: { title: 'Internet', text: 'on the internet' },
  [Origin.TUNNEL]: { title: 'Tunnel', text: 'through a tunnel' },
}

const nameOf = ({ browser }: Device) => browser || 'A browser'

/** Returns for example "Firefox on Windows, from 203.0.113.24 on the internet, today 07:58". */
const describe = (device: Device) =>
  [nameOf(device), device.address && `from ${device.address} ${origins[device.origin].text}`, device.signInTime && when(device.signInTime)].filter(Boolean).join(', ')

/** Tells whether somebody knows a device, and since when. */
function lastSeen({ own, unknown, firstTime }: Device) {
  if (own) return 'This device'
  if (unknown) return 'New device'
  return firstTime ? `Seen since ${dayInText(firstTime)}` : 'Seen before'
}

export function PasskeyLink({ person }: { person: Person }) {
  if (person.blocked) return null
  return <ChangeButton word="Make passkey link" subject={`for ${person.name}`} change={{ case: 'makePasskeyLink', value: { person: person.id } }} />
}

function SignOut({ person, device, primary }: { person: Person; device: Device; primary?: boolean }) {
  return <ChangeButton word="Sign out" primary={primary} subject={nameOf(device)} change={{ case: 'signOutSession', value: { personId: person.id, deviceId: device.id } }} />
}

function UnknownDevice({ person, device }: { person: Person; device: Device }) {
  const mine = person.devices.some(({ own }) => own)
  return (
    <Note
      tone="high"
      title="A device that nobody has seen before signed in"
      action={
        <>
          <ChangeButton word={mine ? 'That was me' : 'Accept'} subject={nameOf(device)} change={{ case: 'acceptDevice', value: { personId: person.id, deviceId: device.id } }} />
          <SignOut primary person={person} device={device} />
        </>
      }
    >
      {describe(device)}. If it was not {mine ? 'you' : person.name}, sign it out, and remove each passkey that {mine ? 'you do' : 'they do'} not know.
    </Note>
  )
}

/** Where a person is signed in, and with what. */
export function PersonAccess({ person }: { person: Person }) {
  const signedIn = person.devices.filter(({ signedIn }) => signedIn)
  return (
    <>
      {person.devices.filter(({ unknown }) => unknown).map((device) => <UnknownDevice key={device.id} person={person} device={device} />)}
      <Section
        title="Signed in now"
        note={signedIn.length > 0 && count(signedIn.length, 'device')}
        actions={<ChangeButton word="Sign out everywhere" subject={person.name} change={{ case: 'signOutPerson', value: { id: person.id } }} />}
      >
        <Table
          label="Signed in now"
          rows={signedIn}
          rowKey={({ id }) => id}
          empty="Nodekeep knows of no device. An app with a sign-in of its own may still have one."
          columns={[
            {
              title: 'Device',
              cell: (device) => (
                <>
                  {nameOf(device)}
                  <span className="text-muted block font-sans">{lastSeen(device)}</span>
                </>
              ),
            },
            {
              title: 'From',
              cell: ({ address, origin }) => (
                <>
                  <span className="break-all">{address || <span className="text-muted">not known</span>}</span>
                  <span className="text-muted block font-sans">{origins[origin].title}</span>
                </>
              ),
            },
            {
              title: 'Since',
              cell: ({ sinceTime, useTime }) => (
                <>
                  {sinceTime && when(sinceTime)}
                  {useTime && <span className="text-muted block font-sans">Last used {when(useTime)}</span>}
                </>
              ),
            },
            { title: '', cell: (device) => <Actions><SignOut person={person} device={device} /></Actions> },
          ]}
        />
      </Section>
      <Section title="Passkeys" note={person.passkeys.length > 0 && person.passkeys.length} actions={<PasskeyLink person={person} />}>
        <Table
          label="Passkeys"
          rows={person.passkeys}
          rowKey={(passkey) => passkey.id}
          empty="There is none yet. Make a link, and let them open it on their own device."
          columns={[
            { title: 'Passkey', cell: (passkey) => passkey.name },
            { title: 'Added', cell: (passkey) => passkey.createTime && dayOf(passkey.createTime) },
            {
              title: '',
              cell: (passkey) => (
                <Actions>
                  <ChangeButton word="Remove" subject={`the passkey ${passkey.name}`} change={{ case: 'removePasskey', value: { personId: person.id, passkeyId: passkey.id } }} />
                </Actions>
              ),
            },
          ]}
        />
      </Section>
    </>
  )
}
