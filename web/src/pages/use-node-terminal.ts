import { useMutation } from '@tanstack/react-query'
import { api, type Change, Topic, useCall } from '../api'
import { RunStatus } from '../gen/nodekeep/v1/change_pb'
import { hold } from '../newer'
import { start, useTell } from '../ui/propose'
import { waitFor } from '../watch-run'

/** Who can open the terminal of the node, and what was recorded there. */
export const useNodeTerminal = () => useCall(['node-terminal'], (signal) => api.getNodeTerminal({}, { signal }), { topics: [Topic.NODE], every: 30 })

/** Makes a change, and waits until its run has ended, or has opened a terminal. */
async function make(change: Change) {
  const {
    run: { id },
  } = await start({ change: { change } })
  const run = await waitFor(id, ({ terminal }) => terminal)
  if (run.status === RunStatus.FAILED) throw new Error(run.summary)
}

const open: Change = { case: 'openTerminal', value: { node: true } }

const changes = {
  'Turn on': [{ case: 'setNodeTerminal', value: { on: true } }, open],
  'Turn off': [{ case: 'setNodeTerminal', value: { on: false } }],
  'Open terminal': [open],
} satisfies Record<string, Change[]>

export type Switch = keyof typeof changes

/** Turns the terminal of the node on or off, and stays on the page that shows it. */
export function useTerminalSwitch() {
  const tell = useTell()
  const { refetch } = useNodeTerminal()
  return useMutation({
    mutationFn: async (word: Switch) => {
      const letGo = hold()
      try {
        for (const change of changes[word]) await make(change)
      } finally {
        letGo()
      }
    },
    onError: tell,
    onSettled: () => refetch(),
  })
}
