function track(value: string) { return value.length; }

export class Box {
  public /* 文 */ constructor(readonly value: string) {
    track(value);
  }
  size() { return this.value.length; }
}

export class Tagged {
  constructor(tag: string);
  constructor(tag: string) {}
}

export class Empty extends Tagged {}
