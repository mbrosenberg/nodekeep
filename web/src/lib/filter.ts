/** Whether one of the texts contains the query, which must be in lower case. */
export function matches(query: string, texts: string[]): boolean {
  return texts.some((text) => text.toLowerCase().includes(query))
}
