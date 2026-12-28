import { Item, Other } from "../model/item";

export function stable() {
  let item = new Item();
  const later = () => item.save();
  return later;
}

export function reassigned(flag: boolean) {
  let item = new Item();
  const later = () => item.save();
  if (flag) item = new Other();
  return later;
}
