import { Queue } from "../model/queue";

export class Inbox {
  private pending = new Queue<string>();
  #archive = new Queue<string>();

  hasPending() {
    return this.pending.size > 0;
  }

  archive(message: string) {
    this.pending.take();
    this.#archive.add(message);
  }

  reset() {
    this.#archive = new Queue<string>();
  }
}
