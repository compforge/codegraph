import { commit } from "./commit";
import { cleanup } from "./cleanup";

export function save() { commit(); }
export function reset() { cleanup(); }
