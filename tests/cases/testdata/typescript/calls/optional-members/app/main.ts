import type { Runner } from "../model/runner"

export function run(runner: Runner) {
  runner.setup?.()
  runner.notify?.()
}

export function unknown(runner: any) {
  runner.setup?.()
}

export function refresh(initial: Runner, copy: boolean) {
  let active = initial
  if (copy) active = { ...initial }
  active.notify?.()
}
