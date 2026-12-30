/** The callbacks in a text with one on each line. */
export const callbacksIn = (text: string) => [...new Set(text.split('\n').map((line) => line.trim()))].filter((line) => line !== '')
