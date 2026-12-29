/** Reads lines such as NAME=value from an .env file. Quotes around a value are not a part of it. */
export function parseEnv(text: string): { name: string; value: string }[] {
  const values = new Map<string, string>()
  for (const line of text.split(/\r?\n/)) {
    const match = /^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*?)\s*$/.exec(line)
    if (!match?.[1]) continue
    const value = match[2] ?? ''
    const quoted = /^(["'])(.*?)\1(?:\s+#.*)?$/.exec(value)
    const plain = quoted ? (quoted[2] ?? '') : value.replace(/\s+#.*$/, '')
    if (plain) values.set(match[1], plain)
  }
  return [...values].map(([name, value]) => ({ name, value }))
}
