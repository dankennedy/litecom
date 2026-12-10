// Values the Vitest global setup (test/server.ts) provides to tests.
import 'vitest'

declare module 'vitest' {
  export interface ProvidedContext {
    httpURL: string
    wsURL: string
    tokens: Record<'root' | 'bob', string>
  }
}
