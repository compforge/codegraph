function record() {}

export class Session {
  #close = async () => { record(); };
  readonly start = function init() { record(); };
  static reset = () => record();

  constructor() { this.start = record; }
  dispose() { this.#close(); this.start(); Session.reset(); }
}

export class Stable {
  readonly run = () => record();
}

export function execute(task: Stable) { task.run(); }
