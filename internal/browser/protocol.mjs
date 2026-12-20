import { CollectorError } from './errors.mjs'

export const validKey = (value) => typeof value === 'string' && /^[A-Za-z0-9_-]{1,96}$/.test(value)

export async function* frames(input, maxBytes = 1024 * 1024, reviver) {
  let parts = []
  let size = 0
  for await (const chunk of input) {
    let start = 0
    while (start < chunk.length) {
      let i = chunk.indexOf(10, start)
      if (i < 0) i = chunk.length
      size += i - start
      if (size > maxBytes) throw new CollectorError('framing')
      parts.push(chunk.subarray(start, i))
      if (i < chunk.length) {
        let req
        try {
          req = JSON.parse(
            new TextDecoder('utf-8', { fatal: true }).decode(Buffer.concat(parts)),
            reviver,
          )
        } catch {
          throw new CollectorError('framing')
        }
        if (req?.v !== 1 || !validKey(req.id) || !validKey(req.op))
          throw new CollectorError('framing')
        yield req
        parts = []
        size = 0
      }
      start = i + 1
    }
  }
  if (size) throw new CollectorError('framing')
}
