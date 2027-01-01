import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { Actions, ButtonLink, ChangeButton } from '../ui/action'
import { Section } from '../ui/parts'
import { Table } from '../ui/table'
import { ContainerName, ContainerStatus } from './container-name'
import { Power } from './power'

/** Containers that somebody has started without Nodekeep, if there are any. */
export function NotManaged({ containers }: { containers: Container[] }) {
  if (containers.length === 0) return null
  return (
    <Section id="not-managed" title="Not managed" note="Somebody has started these without Nodekeep, so nobody updates them or backs them up.">
      <Table
        label="Not managed"
        rows={containers}
        rowKey={(container) => container.id}
        empty=""
        columns={[
          { title: 'Container', cell: (container) => <ContainerName container={container} /> },
          { title: 'State', stack: 'side', cell: (container) => <ContainerStatus container={container} /> },
          {
            title: '',
            cell: (container) => (
              <Actions
                about={{ kind: SubjectKind.CONTAINER, name: container.name }}
                of={container.name}
                more={
                  <>
                    <Power single canStop subject={container.name} workload="" containers={[container]} />
                    <ChangeButton word="Remove" subject={container.name} change={{ case: 'removeContainer', value: { name: container.name } }} />
                  </>
                }
              >
                <ButtonLink word="Take over" label={`Take over ${container.name}`} to="/add-app" search={{ container: container.name }} />
              </Actions>
            ),
          },
        ]}
      />
    </Section>
  )
}
