import type { Client } from "remote-sdk"

export interface Connection {
  client?: Client
  endpoint?: string
}
