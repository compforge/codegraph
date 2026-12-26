class A extends B {}
class B extends A {}

function entry(a: A) { a.missing() }
