import { persist as write } from "./api";
import { audit } from "./audit";

export function submit() { write(); audit(); }
