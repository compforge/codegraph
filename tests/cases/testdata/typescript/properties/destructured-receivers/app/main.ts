import type { Context } from "../model/types";

export function callback(ctx: Context) {
  const { hooks } = ctx;
  return () => hooks?.notify?.(hooks.delay);
}

export function counter(ctx: Context) {
  const { meter: requests } = ctx;
  return {
    increment() {
      requests.add(1);
    },
  };
}
