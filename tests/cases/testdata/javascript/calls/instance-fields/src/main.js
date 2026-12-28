class Item {
  run() {}
}

function replacement() {}

export class Box {
  #item = new Item();

  known() {
    const item = this.#item;
    item.run = replacement;
    this.#item.run();
  }

  unknown(callback) {
    const item = this.#item;
    item.run = callback;
    this.#item.run();
  }
}
