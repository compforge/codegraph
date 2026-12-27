package python

import (
	"github.com/compforge/codegraph/internal/compiler/analysis/module"
	"github.com/compforge/codegraph/internal/compiler/ir"
)

func Environment() module.Environment {
	return module.Environment{Manifest: "pyproject.toml", Builtin: builtin}
}

// builtin identifies standard globals before lexical shadow checks.
func builtin(name string, _ ir.BindingSpace) bool {
	switch name {
	case "False", "None", "True", "NotImplemented", "Ellipsis", "__debug__", "__import__":
		return true
	case "abs", "aiter", "all", "any", "anext", "ascii", "bin", "bool":
		return true
	case "breakpoint", "bytearray", "bytes", "callable", "chr", "classmethod", "compile", "complex":
		return true
	case "delattr", "dict", "dir", "divmod", "enumerate", "eval", "exec", "filter":
		return true
	case "float", "format", "frozenset", "getattr", "globals", "hasattr", "hash", "help":
		return true
	case "hex", "id", "input", "int", "isinstance", "issubclass", "iter", "len":
		return true
	case "list", "locals", "map", "max", "memoryview", "min", "next", "object":
		return true
	case "oct", "open", "ord", "pow", "print", "property", "range", "repr":
		return true
	case "reversed", "round", "set", "setattr", "slice", "sorted", "staticmethod", "str":
		return true
	case "sum", "super", "tuple", "type", "vars", "zip":
		return true
	case "BaseException", "BaseExceptionGroup", "Exception", "ExceptionGroup", "ArithmeticError", "AssertionError", "AttributeError", "BlockingIOError":
		return true
	case "BrokenPipeError", "BufferError", "BytesWarning", "ChildProcessError", "ConnectionAbortedError", "ConnectionError", "ConnectionRefusedError", "ConnectionResetError":
		return true
	case "DeprecationWarning", "EOFError", "EncodingWarning", "EnvironmentError", "FileExistsError", "FileNotFoundError", "FloatingPointError", "FutureWarning":
		return true
	case "GeneratorExit", "IOError", "ImportError", "ImportWarning", "IndentationError", "IndexError", "InterruptedError", "IsADirectoryError":
		return true
	case "KeyError", "KeyboardInterrupt", "LookupError", "MemoryError", "ModuleNotFoundError", "NameError", "NotADirectoryError", "NotImplementedError":
		return true
	case "OSError", "OverflowError", "PendingDeprecationWarning", "PermissionError", "ProcessLookupError", "RecursionError", "ReferenceError", "ResourceWarning":
		return true
	case "RuntimeError", "RuntimeWarning", "StopAsyncIteration", "StopIteration", "SyntaxError", "SyntaxWarning", "SystemError", "SystemExit":
		return true
	case "TabError", "TimeoutError", "TypeError", "UnboundLocalError", "UnicodeDecodeError", "UnicodeEncodeError", "UnicodeError", "UnicodeTranslateError":
		return true
	case "UnicodeWarning", "UserWarning", "ValueError", "Warning", "ZeroDivisionError":
		return true
	}
	return false
}
