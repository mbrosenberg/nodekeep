/** The font of a screen, as CSS writes it. */
export const screenFont = { family: "'IBM Plex Mono', ui-monospace, monospace", size: 13 }

/**
 * Loads a part of the page that has a screen, and its font. A screen measures its cells only once,
 * so the letters of a font that comes later would not fit into them.
 */
export async function withScreenFont<T>(part: Promise<T>) {
  const [loaded] = await Promise.all([part, document.fonts.load(`${screenFont.size}px ${screenFont.family}`).catch(() => undefined)])
  return loaded
}
