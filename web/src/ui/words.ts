/**
 * Filled is the one action that the page is for now. Outlined is every other one that changes the
 * server. Plain is what is not urgent, and a link leads to more of the same.
 */
export type Kind = 'filled' | 'outlined' | 'plain' | 'link'

interface Style {
  kind?: Kind
  /** Tells that it adds something, with a sign. */
  plus?: boolean
  /** What a button says while a quick action goes on, and after it. Without them, the panel shows the action. */
  doing?: string
  done?: string
}

/**
 * The words on buttons. Each action has one name everywhere, and one look. A button can
 * only have a name from this list.
 */
const words = {
  'Apply patch': { kind: 'filled' },
  Update: { kind: 'filled' },
  'Update all': { kind: 'filled' },
  'Apply all patches': { kind: 'filled' },
  Accept: { kind: 'plain', doing: 'Accepting', done: 'Accepted' },
  Fix: { kind: 'filled' },
  'Fix all': { kind: 'filled' },
  Keep: { kind: 'filled' },
  Save: { kind: 'filled', doing: 'Saving', done: 'Saved' },
  'Add app': { kind: 'filled', plus: true },
  'Add secret': { kind: 'filled', plus: true, doing: 'Adding', done: 'Added' },
  'Add file': { kind: 'filled', plus: true },
  'Add folder': { plus: true, doing: 'Adding', done: 'Added' },
  'Choose folder': {},
  'Write text': {},
  Rename: { doing: 'Renaming', done: 'Renamed' },
  Move: { doing: 'Moving', done: 'Moved' },
  Replace: {},
  'Keep both': {},
  'Add address': { kind: 'filled', plus: true },
  'Add name': { kind: 'filled', plus: true, doing: 'Adding', done: 'Added' },
  'Add person': { kind: 'filled', plus: true, doing: 'Adding', done: 'Added' },
  'Add group': { kind: 'filled', plus: true, doing: 'Adding', done: 'Added' },
  'Add key': { kind: 'filled', plus: true, doing: 'Adding', done: 'Added' },
  'Add rule': { kind: 'filled', plus: true, doing: 'Adding', done: 'Added' },
  'Add job': { kind: 'filled', plus: true },
  'Add playbook': { kind: 'filled', plus: true },
  'Add mail server': { kind: 'filled', plus: true },
  'Add place': { kind: 'filled', plus: true },
  'Swap places': { doing: 'Swapping', done: 'Swapped' },
  'Use disk': { kind: 'filled' },
  'Move data': { kind: 'filled' },
  Allow: { doing: 'Allowing', done: 'Allowed' },
  Block: { doing: 'Blocking', done: 'Blocked' },
  Unblock: { doing: 'Unblocking', done: 'Unblocked' },
  'Turn on': { kind: 'filled', doing: 'Turning on', done: 'Turned on' },
  'Turn off': { doing: 'Turning off', done: 'Turned off' },

  Back: { kind: 'plain' },
  'Sign in with passkey': { kind: 'filled' },
  'Back up': { kind: 'filled' },
  Restore: { kind: 'filled', doing: 'Restoring', done: 'Restored' },
  Scan: {},
  Check: {},
  'Look now': { kind: 'link' },
  Test: {},
  Run: {},
  Play: {},
  Restart: { doing: 'Restarting', done: 'Restarted' },
  Renew: { doing: 'Renewing', done: 'Renewed' },
  Stop: { doing: 'Stopping', done: 'Stopped' },
  Start: { doing: 'Starting', done: 'Started' },
  'Shut down': {},
  Undo: { doing: 'Undoing', done: 'Undone' },
  'Go back': { doing: 'Going back', done: 'Went back' },
  Remove: { doing: 'Removing', done: 'Removed' },
  'Remove now': { doing: 'Removing', done: 'Removed' },
  'Clean up': { kind: 'filled' },
  'Take over': {},
  Change: {},
  'Open terminal': {},
  'Show value': { kind: 'link' },
  'Make passkey link': {},
  Show: { kind: 'link' },
  'Show files': { kind: 'link' },
  'Connect GitHub': {},
  Open: {},
  Discard: { kind: 'plain' },
  End: { doing: 'Ending', done: 'Ended' },
  Cancel: { kind: 'plain' },
  Copy: {},
  Copied: {},
  Download: {},
  'Only problems': {},
  Follow: {},
  'Show more': { kind: 'link' },
  'Show all': { kind: 'link' },
  Hide: { kind: 'plain' },
  'Show log': { kind: 'link' },
  'Hide log': { kind: 'link' },
  'Try again': {},
  'That was me': { kind: 'plain', doing: 'Accepting', done: 'Accepted' },
  'Sign out': { kind: 'plain', doing: 'Signing out', done: 'Signed out' },
  'Sign out everywhere': { doing: 'Signing out', done: 'Signed out' },
  Continue: { kind: 'filled' },
  Clear: { kind: 'plain' },
  'Hide value': { kind: 'link' },
  Close: { kind: 'plain' },
  Reload: { kind: 'filled' },
} satisfies Record<string, Style>

/** What a button does with so many chosen rows. */
type Counted = `Apply ${number} ${'patch' | 'patches'}` | `Fix ${number} ${'rule' | 'rules'}`

export type Word = keyof typeof words | Counted

export const styleOf = (word: Word): Style => (Object.hasOwn(words, word) ? words[word as keyof typeof words] : {})

/** What a button says while its action goes on. */
export const doingOf = (word: Word) => styleOf(word).doing ?? 'Working'

/** What its receipt says. */
export const doneOf = (word: Word) => styleOf(word).done ?? 'Done'
