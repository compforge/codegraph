import { get } from "./provider";
import { invoke } from "./helper";

export function run() { invoke(get()); }
