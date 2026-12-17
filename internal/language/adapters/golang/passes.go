package golang

import "github.com/compforge/codegraph/internal/compiler/pass"

func Passes() pass.Set {
	return pass.Set{
		pass.Imports:     bindImports,
		pass.Receivers:   bindReceivers,
		pass.Heritage:    bindHeritage,
		pass.Contracts:   contracts,
		pass.Names:       names,
		pass.Signatures:  signatures,
		pass.Callables:   callables,
		pass.Expressions: expressions,
		pass.Members:     members,
		pass.References:  references,
		pass.Calls:       calls,
		pass.Arguments:   arguments,
		pass.Dispatch:    dispatch,
		pass.TypeRoles:   typeRoles,
	}
}
