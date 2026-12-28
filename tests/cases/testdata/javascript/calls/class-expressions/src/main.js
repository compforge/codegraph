function track() {}

const Box = class {
  constructor() { track(); }
};

const Empty = class {};
