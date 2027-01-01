/** Returns the day after so many days, as a field for a date has it. */
export function dayAfter(days: number) {
  const date = new Date()
  date.setDate(date.getDate() + days)
  return new Intl.DateTimeFormat('en-CA').format(date)
}
