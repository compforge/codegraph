import type { Done, Failed } from "../model/types";

export function message(value: Done | Failed, quiet: boolean) {
  if (value.output !== undefined && quiet) return;
  return "reason" in value ? value.reason : undefined;
}

export function output(value: Done | readonly string[]) {
  return "output" in value ? value.output : value[0];
}
