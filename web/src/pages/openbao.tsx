import { api, Topic, useCall } from '../api'
import { ChangeButton } from '../ui/action'
import { count } from '../ui/format'
import { Facts, Item, Load, Note, Section, Status } from '../ui/parts'

/** What only the page of OpenBao has: whether it is open, and the access that Nodekeep has to it. */
export function OpenBao() {
  const vault = useCall(['vault'], (signal) => api.getVault({}, { signal }), { topics: [Topic.SECRETS, Topic.WORKLOADS] })
  return (
    <Load from={vault}>
      {(vault) => (
        <>
          {!vault.open && (
            <Note title="OpenBao is locked" action={<ChangeButton word="Restart" subject="OpenBao" change={{ case: 'restart', value: { workload: 'openbao', container: '' } }} />}>
              No app can get a secret. Nodekeep opens it when it starts again.
            </Note>
          )}
          <Section title="Secrets">
            <Facts
              facts={[
                ['State', vault.open ? <Status mark="good">open</Status> : <Status mark="wrong">locked</Status>],
                ['Version', vault.version || 'Not known'],
                ['Holds', count(vault.secrets, 'secret')],
                ['Reachable by', ['Nodekeep', ...vault.reachableBy].join(', ')],
              ]}
            />
            {vault.open && (
              <Item title="Access of Nodekeep" action={<ChangeButton word="Renew" subject="the access of Nodekeep" change={{ case: 'renewAccess', value: {} }} />}>
                Its credentials are in a file that only root can read. Renew them if somebody else may have seen it.
              </Item>
            )}
          </Section>
        </>
      )}
    </Load>
  )
}
