import { api, Topic, useCall } from '../api'
import type { SecretAccess as Access } from '../gen/nodekeep/v1/secret_pb'
import { Button, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Toggle } from '../ui/form'
import { count, when } from '../ui/format'
import { Load, Rows, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'

/** Which services of an app may ask OpenBao for its secrets themselves. */
export function SecretAccess({ app }: { app: string }) {
  const access = useCall(['secret-access'], (signal) => api.listSecretAccess({}, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })
  return (
    <Load from={access}>
      {({ apps }) => apps.filter((access) => access.app === app).map((access) => <AccessOf key={`${access.app} ${access.services.join()} ${access.canWrite}`} access={access} />)}
    </Load>
  )
}

function AccessOf({ access }: { access: Access }) {
  const { draft, change, savedBy } = useDraft(`access of ${access.app}`, { direct: access.services, write: access.canWrite })
  const { write } = draft
  // A new Compose file may have dropped a service that had access.
  const direct = draft.direct.filter((name) => access.availableServices.includes(name))
  const propose = usePropose(undefined, savedBy)
  const changed = write !== access.canWrite || direct.toSorted().join() !== access.services.toSorted().join()
  return (
    <Section
      id="access"
      title="Access to OpenBao"
      note={`${count(access.secrets, 'secret')}${access.lastReadTime ? `, last read ${when(access.lastReadTime)}` : ''}`}
      actions={
        changed ? (
          <Button
            word="Save"
            label={`Save the access of ${access.title}`}
            disabled={propose.isPending}
            onClick={() => propose.mutate({ case: 'setSecretAccess', value: { app: access.app, services: direct, canWrite: write && direct.length > 0 } })}
          />
        ) : (
          access.services.length > 0 && <ChangeButton word="Renew" subject={`the access of ${access.title}`} change={{ case: 'renewAccess', value: { app: access.app } }} />
        )
      }
    >
      <p className="type-sentence text-bone-2">Nodekeep hands the secrets over when a container starts. Only an app that can talk to OpenBao needs an access of its own.</p>
      <Rows>
        {access.availableServices.map((service) => (
          <Toggle
            key={service}
            title={`${service} asks OpenBao itself`}
            text="It gets its own access and sees only the secrets of this app."
            checked={direct.includes(service)}
            onChange={(on) => change({ direct: on ? [...direct, service] : direct.filter((name) => name !== service) })}
          />
        ))}
        {direct.length > 0 && <Toggle title="It may change them too" checked={write} onChange={(write) => change({ write })} />}
      </Rows>
    </Section>
  )
}
