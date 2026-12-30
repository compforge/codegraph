import { format, save } from "./lib";

export function run() {
  const message = format`hello`;
  save(message);
}
