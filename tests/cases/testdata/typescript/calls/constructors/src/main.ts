import { Box as Package, Empty, Tagged } from "./lib/box";

export function create() {
  new Tagged("one");
  new Empty("two");
  return new Package("item").size();
}
