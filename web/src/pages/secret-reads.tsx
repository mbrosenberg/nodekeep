import { api, Topic, useCall } from '../api'
import { Button } from '../ui/action'
import { lately, nameOf } from '../ui/format'
import { Load, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { finds, wordsOf } from './security-filter'

interface SecretReadsProps {
  /** Shows only what has this in it. */
  text: string
  /** Shows only what OpenBao has refused. */
  problems?: boolean
  onProblems: (problems: boolean) => void
}

/** Who has asked OpenBao for what. */
export function SecretReads({ text, problems = false, onProblems }: SecretReadsProps) {
  const reads = useCall(['secret-reads'], (signal) => api.listSecretReads({}, { signal }), { topics: [Topic.SECRETS, Topic.RUNS], every: 60 })
  const fits = finds(text)
  return (
    <Load from={reads}>
      {({ reads }) => (
        <Section title="Requests to OpenBao" note="The newest first" actions={<Button word="Only problems" pressed={problems} onClick={() => onProblems(!problems)} />}>
          <Table
            compact
            label="Secret reads"
            rows={reads.map((read, index) => ({ ...read, index })).filter((read) => (read.refused || !problems) && fits(wordsOf(read.actor, read.action, read.target, read.address)))}
            rowKey={(read) => String(read.index)}
            empty={text ? 'Nothing matches.' : problems ? 'OpenBao has refused nothing.' : 'Nobody has read a secret yet.'}
            columns={[
              { title: 'When', stack: 'fact', width: 140, cell: (read) => read.time && <span className="text-bone-2">{lately(read.time)}</span> },
              { title: 'Who', stack: 'fact', width: 168, cell: (read) => nameOf(read.actor) },
              { title: 'Did', stack: 'fact', width: 120, cell: (read) => <span className="first-letter:uppercase inline-block">{read.action}</span> },
              { title: 'What', stack: 'name', width: 380, cell: (read) => <span className="type-mono break-all">{read.target}</span> },
              { title: 'From', rank: 3, width: 160, cell: (read) => <span className="type-mono">{read.address}</span> },
              { title: 'Result', stack: 'side', width: 120, cell: (read) => (read.refused ? <Status mark="wrong">refused</Status> : <Status mark="done">done</Status>) },
            ]}
          />
        </Section>
      )}
    </Load>
  )
}
