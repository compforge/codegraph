import type { Result } from "../model/result"

export function read(result: Result<string>) {
  return result.value
}

export function bracket(result: Result<string>) {
  return result["value"]
}

export function narrowed(result: Result<string>) {
  if (result.kind === "pending") return result.value
  return result["value"]
}

export function missing(result: Result<string> | { id: number }) {
  return result.value
}

export function write(result: Result<string>) {
  result.value = "updated"
}

export function invoke(result: Result<() => void>) {
  result.value?.()
}
