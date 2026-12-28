export class Queue<T> {
  private items: T[] = [];

  get size() { return this.items.length; }
  add(value: T) { this.items.push(value); }
  take() { return this.items.shift(); }
}
