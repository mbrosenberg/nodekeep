import { expect, test } from 'vitest'
import { linesOfService, variablesOfService } from './email-variables'

test('shows the variables of a service as lines, and reads them again', () => {
  const variables = [
    { service: 'web', name: 'SMTP_HOST', value: '${EMAIL_HOST}' },
    { service: 'worker', name: 'MAIL_URL', value: 'smtp://${EMAIL_USER}@${EMAIL_HOST}?tls=no' },
    { service: 'web', name: 'SMTP_TLS', value: '' },
  ]
  expect(linesOfService(variables, 'web')).toBe('SMTP_HOST=${EMAIL_HOST}\nSMTP_TLS=')
  expect(variablesOfService(linesOfService(variables, 'web'), 'web')).toEqual([variables[0], variables[2]])
  expect(variablesOfService(linesOfService(variables, 'worker'), 'worker')).toEqual([variables[1]])
  expect(linesOfService(variables, 'other')).toBe('')
})

test('takes lines as people write them', () => {
  expect(variablesOfService('\n  SMTP_HOST = ${EMAIL_HOST} \r\n\n', 'web')).toEqual([{ service: 'web', name: 'SMTP_HOST', value: '${EMAIL_HOST}' }])
  // The node says what is wrong with it.
  expect(variablesOfService('SMTP_HOST', 'web')).toEqual([{ service: 'web', name: 'SMTP_HOST', value: '' }])
})
