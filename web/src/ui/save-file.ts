/** Lets the browser save something as a file. */
export function saveFile(name: string, content: string | Blob) {
  const link = document.createElement('a')
  link.href = URL.createObjectURL(typeof content === 'string' ? new Blob([content], { type: 'text/plain' }) : content)
  link.download = name
  link.click()
  // Browsers begin to read it only after the click, and a large one takes a while.
  setTimeout(() => URL.revokeObjectURL(link.href), 60_000)
}

/** Lets the browser load a file itself, so that it shows how far it is and goes on after a break. */
export function openAddress(address: string) {
  const link = document.createElement('a')
  link.href = address
  link.download = ''
  link.click()
}
