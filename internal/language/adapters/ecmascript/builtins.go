package ecmascript

// Builtin identifies standard globals before lexical shadow checks.
func Builtin(name string) bool {
	switch name {
	case "globalThis", "Infinity", "NaN", "undefined", "eval", "isFinite", "isNaN", "parseFloat":
		return true
	case "parseInt", "decodeURI", "decodeURIComponent", "encodeURI", "encodeURIComponent":
		return true
	case "Object", "Function", "Boolean", "Symbol", "Error", "AggregateError", "EvalError", "RangeError":
		return true
	case "ReferenceError", "SyntaxError", "TypeError", "URIError", "Number", "BigInt", "Math", "Date":
		return true
	case "String", "RegExp", "Array", "Int8Array", "Uint8Array", "Uint8ClampedArray", "Int16Array", "Uint16Array":
		return true
	case "Int32Array", "Uint32Array", "Float32Array", "Float64Array", "BigInt64Array", "BigUint64Array", "Map", "Set":
		return true
	case "WeakMap", "WeakSet", "ArrayBuffer", "SharedArrayBuffer", "DataView", "Atomics", "JSON", "WeakRef":
		return true
	case "FinalizationRegistry", "Iterator", "Promise", "Reflect", "Proxy", "Intl", "WebAssembly":
		return true
	}
	return false
}
