/** The name of a volume. Docker makes up a long one if nobody gives it a name. */
export const shortName = (name: string) => (/^[0-9a-f]{64}$/.test(name) ? name.slice(0, 12) : name)
