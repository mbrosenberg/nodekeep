import type { ReadPlaybookResponse } from '../gen/nodekeep/v1/automation_pb'
import { Line, Note, Section } from '../ui/parts'
import { TaskList } from './task-list'
import { useSession } from './use-session'
import { Warnings } from './warnings'

export type Reading = Pick<ReadPlaybookResponse, 'tasks' | 'variables' | 'secrets' | 'computesSecrets' | 'problem' | 'warnings'>

interface WhatItDoesProps {
  reading: Reading
  /** Whether it gets only the secrets that it names. */
  limited?: boolean
  /** Whether the page says elsewhere what it reads. */
  brief?: boolean
  note?: string
}

/** What a playbook does on the node, and what somebody should know before it does. */
export function WhatItDoes({ reading: { tasks, secrets, computesSecrets, problem, warnings }, limited, brief, note }: WhatItDoesProps) {
  const node = useSession().data?.node?.name || 'the node'
  return (
    <Section title="What it does" note={note}>
      {tasks.length > 0 && <TaskList tasks={tasks} />}
      {problem && <Note title="This cannot run">{problem}</Note>}
      {warnings.length > 0 && (
        <div data-rows className="rows">
          <Warnings warnings={warnings} />
        </div>
      )}
      {computesSecrets && <Line mark="look">It works out the name of a secret while it runs{limited ? ', and does not get that one' : ''}.</Line>}
      {tasks.length > 0 && (
        <p className="type-small text-bone-3">
          It runs as root on {node}, and ends after 6 hours at the latest.
          {!brief && secrets.length === 0 && !computesSecrets && ' It reads no secret.'}
          {!brief && secrets.length > 0 && (
            <>
              {' '}
              It reads{' '}
              {secrets.map((secret, index) => (
                <span key={secret}>
                  {index > 0 && ', '}
                  <span className="type-mono-small text-bone-2 break-all">{secret}</span>
                </span>
              ))}
              .
            </>
          )}
        </p>
      )}
    </Section>
  )
}
