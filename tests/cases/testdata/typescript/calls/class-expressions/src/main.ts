function track(value: string) {}

class Base {}

const Box = class extends Base {
  constructor(readonly value: string) {
    super();
    track(value);
  }
};
