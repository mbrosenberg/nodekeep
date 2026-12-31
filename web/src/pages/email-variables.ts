import type { EmailVariable } from '../gen/nodekeep/v1/email_pb'

export type Variables = Pick<EmailVariable, 'service' | 'name' | 'value'>[]

/** Writes the variables of a service as lines such as SMTP_HOST=${EMAIL_HOST}. */
export const linesOfService = (variables: Variables, service: string) =>
  variables
    .filter((variable) => variable.service === service)
    .map(({ name, value }) => `${name}=${value}`)
    .join('\n')

/** Reads such lines. What has no value stays in, because an app can need an empty variable. */
export const variablesOfService = (text: string, service: string): Variables =>
  text
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line !== '')
    .map((line) => {
      const at = line.indexOf('=')
      return { service, name: at < 0 ? line : line.slice(0, at).trim(), value: at < 0 ? '' : line.slice(at + 1).trim() }
    })
