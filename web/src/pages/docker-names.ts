import type { Image } from '../gen/nodekeep/v1/docker_pb'

export const nameOfImage = (image: Image) => image.names[0] ?? image.id.replace('sha256:', '').slice(0, 12)

/** The name of a volume. Docker makes up a long one if nobody gives it a name. */
export const shortName = (name: string) => (/^[0-9a-f]{64}$/.test(name) ? name.slice(0, 12) : name)
