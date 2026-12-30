/** Reads lines such as NAME=value from an .env file. Quotes around a value are not a part of it. */
export function parseEnv(text: string): { name: string; value: string }[] {
  const values = new Map<string, string>()
  let rest = text.replace(/\r\n?/g, '\n')
  while (rest) {
    const entry = /^[ \t]*(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)[ \t]*=/.exec(rest)
    // A value in quotes can have several lines, such as a private key.
    const quoted = entry && /^[ \t]*(["'])([^]*?)\1(?:[ \t]*|[ \t]+#.*)(?:\n|$)/.exec(rest.slice(entry[0].length))
    if (entry?.[1] && quoted?.[2] !== undefined) {
      if (quoted[2]) values.set(entry[1], quoted[2])
      rest = rest.slice(entry[0].length + quoted[0].length)
      continue
    }
    const line = rest.split('\n', 1)[0] ?? ''
    const plain = entry && line.slice(entry[0].length).replace(/\s+#.*$/, '').trim()
    if (entry?.[1] && plain) values.set(entry[1], plain)
    rest = rest.slice(line.length + 1)
  }
  return [...values].map(([name, value]) => ({ name, value }))
}
