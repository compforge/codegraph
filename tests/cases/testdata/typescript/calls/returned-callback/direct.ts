import { save } from "./lib";
import { audit } from "./audit";

export function direct() { save(); audit(); }
