// Sends requests to demux on new connections until it is told to stop, and
// fails if any of them failed. run.sh restarts demux in the meantime.
import { request } from 'node:http'

const workers = 20
let total = 0
let stopping = false
const failures = new Map()

const get = () =>
  new Promise((resolve) => {
    const req = request('http://demux/healthz', { agent: false, timeout: 5000 }, (res) => {
      res.resume()
      res.on('end', () => resolve(res.statusCode === 200 ? '' : `status ${res.statusCode}`))
      res.on('error', (err) => resolve(err.code ?? err.message))
    })
    req.on('timeout', () => req.destroy(new Error('timeout')))
    req.on('error', (err) => resolve(err.code ?? err.message))
    req.end()
  })

process.on('SIGTERM', () => (stopping = true))
console.log('sending requests')
await Promise.all(
  Array.from({ length: workers }, async () => {
    while (!stopping) {
      const failure = await get()
      total++
      if (failure) failures.set(failure, (failures.get(failure) ?? 0) + 1)
      await new Promise((resolve) => setTimeout(resolve, 20))
    }
  }),
)
console.log(`${total} requests, failed: ${JSON.stringify(Object.fromEntries(failures))}`)
process.exit(failures.size > 0 || total === 0 ? 1 : 0)
