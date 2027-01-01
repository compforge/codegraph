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

export function shared(flag: boolean) {
  let item = new Item();
  const first = () => item.save();
  const second = () => item.save();
  if (flag) item = new Other();
  const final = () => item.save();
  return [first, second, final];
}
