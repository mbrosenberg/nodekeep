import type { PlaybookTask } from '../gen/nodekeep/v1/automation_pb'
import { noteOfTask } from './automation-texts'

/** What a playbook does, task by task. */
export function TaskList({ tasks }: { tasks: PlaybookTask[] }) {
  return (
    <ol aria-label="Its tasks" data-rows className="rows">
      {tasks.map((task, index) => (
        <li key={index} className="flex items-baseline gap-x-3 py-3">
          <span className="type-mono text-bone-3 w-4 flex-none">{index + 1}</span>
          <div className="flex min-w-0 flex-1 flex-wrap items-baseline justify-between gap-x-4">
            <p className="min-w-0 break-words">{task.title}</p>
            <p className="type-small text-bone-3">{noteOfTask(task)}</p>
            {task.title !== task.module && <p className="type-mono-small text-bone-3 mt-0.5 basis-full break-all">{task.module}</p>}
          </div>
        </li>
      ))}
    </ol>
  )
}
