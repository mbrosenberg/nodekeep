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
