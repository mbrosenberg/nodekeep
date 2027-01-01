import type { PlaybookVariable } from '../gen/nodekeep/v1/automation_pb'

type Values = Record<string, string>

/** Leaves out the values for variables that the playbook does not have any more, such as after somebody has renamed one. */
export const valuesFor = (variables: PlaybookVariable[], values: Values): Values => Object.fromEntries(Object.entries(values).filter(([name, value]) => value !== '' && variables.some((variable) => variable.name === name)))

/** The first variable that needs a value and has none. */
export const missingIn = (variables: PlaybookVariable[], values: Values) => variables.find(({ name, required }) => required && !values[name]?.trim())

const truths = new Map([['true', true], ['yes', true], ['on', true], ['false', false], ['no', false], ['off', false]])

/** Whether Ansible reads a text as true or as false. It is undefined for every other text. */
export const truthOf = (text: string) => truths.get(text.toLowerCase())
