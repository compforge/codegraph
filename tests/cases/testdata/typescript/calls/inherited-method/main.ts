class Base {
  run() {}
}
class Mid extends Base {}
class Child extends Mid {}

function entry(c: Child) { c.run() }
