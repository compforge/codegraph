import type { Done, Failed } from "../model/types";

export function message(value: Done | Failed, quiet: boolean) {
  if (value.output !== undefined && quiet) return;
  return "reason" in value ? value.reason : undefined;
}
