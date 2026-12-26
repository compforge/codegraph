class Base {
  run() {}
}
class Mid extends Base {}
class Child extends Mid {
  entry() { this.run() }
}
