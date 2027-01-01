import type { AppSource } from '../gen/nodekeep/v1/app_pb'
import type { Playbook } from '../gen/nodekeep/v1/automation_pb'

/** What somebody edits on the page of a playbook. */
export interface Text {
  content: string
  source?: AppSource
  path: string
  /** The file on GitHub that the text began with. */
  file?: { content: string; commit: string; secrets: string[] }
}

export function textOf(playbook: Playbook | undefined, content: string): Text {
  const commit = playbook?.origin?.commit
  return { content, source: playbook?.source, path: playbook?.path ?? '', file: playbook && commit ? { content, commit, secrets: playbook.secrets } : undefined }
}

/** Whether the text is that of GitHub, which reads only the secrets that it names. */
export const isOfGitHub = ({ content, file }: Text) => file !== undefined && file.content === content

/**
 * What saves a text. Nodekeep gets a file that nobody has changed from GitHub itself, and lets it
 * read the secrets that the page has shown.
 */
export function savedText(text: Text) {
  const { content, source, path, file } = text
  const from = { source, path, commit: file?.commit ?? '' }
  return isOfGitHub(text) ? { ...from, secrets: file?.secrets ?? [] } : { ...from, content }
}

/** A file in a repository on GitHub. */
export interface FileDraft {
  repository: string
  /** Empty for the main branch. */
  ref: string
  path: string
}

/** What an empty playbook begins with. */
export const emptyPlaybook = `- name: Say in a few words what this is for
  hosts: localhost
  gather_facts: false
  tasks:
`

/** Tasks to begin with. The first line of each has the indentation of a list of tasks. */
export const snippets: [string, string][] = [
  ['', 'Choose one'],
  ['    - name: Back up the shop\n      nodekeep.core.backup:\n        app: shop\n', 'Back up an app'],
  ['    - name: Update the shop\n      nodekeep.core.app:\n        name: shop\n        version: newest\n', 'Update an app'],
  ['    - name: Restart the shop\n      nodekeep.core.app:\n        name: shop\n        state: restarted\n', 'Start, stop, or restart an app'],
  ['    - name: Wait until the shop answers\n      ansible.builtin.uri:\n        url: https://shop.home.example.dev/health\n      register: answer\n      until: answer.status == 200\n      retries: 20\n      delay: 3\n', 'Wait until an address answers'],
  ['    - name: Call the shop with a secret\n      ansible.builtin.uri:\n        url: https://shop.home.example.dev/release\n        headers:\n          Authorization: "Bearer {{ lookup(\'nodekeep.core.secret\', \'apps/shop/TOKEN\') }}"\n', 'Use a secret'],
  ['    - name: Say that it is done\n      nodekeep.core.message:\n        title: The shop is up to date\n', 'Send a message'],
  ['    - name: Write a file\n      ansible.builtin.copy:\n        dest: /etc/example.conf\n        content: |\n          key = value\n        mode: "0644"\n', 'Write a file on the node'],
]
