import type { Chosen } from './uploads'

/** Returns the files that somebody drops on the page, also those in folders, and the folders with nothing in them. */
export async function readDropped(items: DataTransferItemList): Promise<Chosen[]> {
  // The browser forgets the items as soon as something waits.
  const dropped = [...items].map((item) => item.webkitGetAsEntry() ?? item.getAsFile())
  const files = dropped.map((from) => (from instanceof File ? [{ name: from.name, file: from }] : from ? readEntry(from, '') : []))
  return (await Promise.all(files)).flat()
}

async function readEntry(entry: FileSystemEntry, folder: string): Promise<Chosen[]> {
  const name = folder + entry.name
  if (entry.isFile) return [{ name, file: await new Promise<File>((done, fail) => (entry as FileSystemFileEntry).file(done, fail)) }]
  const reader = (entry as FileSystemDirectoryEntry).createReader()
  const files: Chosen[] = []
  for (;;) {
    // It returns a part of a large folder each time, and nothing at the end.
    const entries = await new Promise<FileSystemEntry[]>((done, fail) => reader.readEntries(done, fail))
    if (entries.length === 0) return files.length > 0 ? files : [{ name, file: new File([], entry.name, { lastModified: 0 }), emptyFolder: true }]
    for (const inside of entries) files.push(...(await readEntry(inside, `${name}/`)))
  }
}

/** Opens the window of the browser that chooses files, or a whole folder. */
export function chooseFiles(folder: boolean): Promise<Chosen[]> {
  const input = document.createElement('input')
  input.type = 'file'
  input.multiple = true
  input.webkitdirectory = folder
  return new Promise((done) => {
    input.addEventListener('change', () => done([...(input.files ?? [])].map((file) => ({ name: file.webkitRelativePath || file.name, file }))))
    input.addEventListener('cancel', () => done([]))
    input.click()
  })
}
