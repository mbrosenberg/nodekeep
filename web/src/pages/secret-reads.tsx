import { api, Topic, useCall } from '../api'
import { Button } from '../ui/action'
import { nameOf, when } from '../ui/format'
import { Load, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'

interface SecretReadsProps {
  /** Shows only what OpenBao has refused. */
  problems?: boolean
  onProblems: (problems: boolean) => void
}

/** Who has asked OpenBao for what. */
export function SecretReads({ problems = false, onProblems }: SecretReadsProps) {
  const reads = useCall(['secret-reads'], (signal) => api.listSecretReads({}, { signal }), { topics: [Topic.SECRETS, Topic.RUNS], every: 60 })
  return (
    <Load from={reads}>
      {({ reads }) => (
        <Section title="Requests to OpenBao" note="The newest first" actions={<Button word="Only problems" pressed={problems} onClick={() => onProblems(!problems)} />}>
          <Table
            label="Secret reads"
            rows={reads.filter((read) => read.refused || !problems).map((read, index) => ({ ...read, index }))}
            rowKey={(read) => String(read.index)}
            empty={problems ? 'OpenBao has refused nothing.' : 'Nobody has read a secret yet.'}
            columns={[
              { title: 'Who', cell: (read) => nameOf(read.actor) },
              { title: 'Did', cell: (read) => read.action },
              { title: 'What', cell: (read) => <span className="type-mono break-all">{read.target}</span> },
              { title: 'When', cell: (read) => read.time && <span className="whitespace-nowrap">{when(read.time)}</span> },
              { title: 'From', rank: 3, cell: (read) => <span className="type-mono">{read.address}</span> },
              { title: 'Result', cell: (read) => (read.refused ? <Status mark="wrong">refused</Status> : <Status mark="done">done</Status>) },
            ]}
          />
        </Section>
      )}
    </Load>
  )
}
