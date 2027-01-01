import { type Timestamp, timestampFromDate } from '@bufbuild/protobuf/wkt'

/** Returns the day after so many days, as a field for a date has it. */
export function dayAfter(days: number) {
  const date = new Date()
  date.setDate(date.getDate() + days)
  return new Intl.DateTimeFormat('en-CA').format(date)
}

/** How many days somebody can accept something for, at most. */
export const mostDays = 365

/** Returns the time at which a day of such a field is over. */
export const endOf = (day: string): Timestamp => timestampFromDate(new Date(`${day}T23:59:00`))
