interface Handler {
  run?(): void
}

export class Local {
  run() {}
}

export function known(handlers: Map<string, Handler>) {
  const handler = handlers.get("default")!
  handler.run?.()
}

export function unknown(handler: any) {
  handler.run?.()
}
