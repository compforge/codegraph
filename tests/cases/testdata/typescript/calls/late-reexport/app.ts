import { persist as write } from "./bridge";

export { write as send };
export function run() { write(); }
