import { save } from "./store";
import { send } from "./absent";

export function run() {}
export function persist() { save(); }
export function notify() { send(); }
