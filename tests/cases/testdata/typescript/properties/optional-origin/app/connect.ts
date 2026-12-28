import type { Client } from "remote-sdk"
import type { Connection } from "../model/connection"

export function connect(ctx: Connection, client: Client) {
  ctx.client = client
  ctx.endpoint = client.endpoint
  ctx.client?.open()
}
