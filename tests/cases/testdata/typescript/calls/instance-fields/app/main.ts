import { Item, replacement } from "../model/item";

export class Box {
  private item = new Item();
  private lazy?: Item;

  overrideMethod() {
    this.item.run = replacement;
    this.item.run();
  }

  replaceInstance() {
    this.item.run = replacement;
    this.item = new Item();
    this.item.run();
  }

  initialize() {
    this.lazy ??= new Item();
    this.lazy.run();
  }
}
