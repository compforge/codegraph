package main

import (
	"strings"

	cg "github.com/compforge/codegraph"
)

// Vary one part of the method set at a time. The call through Service
// and the additional candidate from an observed injection are independent.
func methods() []fixture {
	var out []fixture
	for _, tc := range []struct {
		name, required, provided, extra string
		pointer, embedded, promoted     bool
		basis                           string
	}{
		{name: "value", required: "int", provided: "int", basis: "value_method_set"},
		{name: "pointer", required: "int", provided: "int", pointer: true, basis: "pointer_method_set"},
		{name: "embedded", required: "int", provided: "int", embedded: true, basis: "value_method_set"},
		{name: "promoted", required: "int", provided: "int", promoted: true, basis: "value_method_set"},
		{name: "alias", required: "[]Alias", provided: "[]int", basis: "value_method_set"},
		{name: "composite", required: "[]int", provided: "[]string"},
		{name: "missing-other", required: "int", provided: "int", extra: ";Close()"},
		{name: "variadic", required: "...int", provided: "[]int"},
		{name: "partial", required: "[]Missing", provided: "[]Missing", basis: "method_name_set"},
	} {
		contract, origin := "type Service interface{Run("+tc.required+")"+tc.extra+"}", "Service.Run"
		if tc.embedded {
			contract = "type Base interface{Run(int)};type Service interface{Base}"
			origin = "Base.Run"
		}
		recv, impl := "Worker", "type Worker struct{}"
		if tc.promoted {
			recv, impl = "Unit", "type Unit struct{};type Worker struct{Unit}"
		}
		target := recv + ".Run"
		if tc.pointer {
			recv = "*" + recv
		}
		value := "0"
		if strings.HasPrefix(tc.required, "[]") {
			value = "nil"
		}
		api := document("api/service.go", "package api;type Alias = int;"+contract+";func Use(s Service){s.Run("+value+")}")
		impl += ";func(" + recv + ") Run(" + tc.provided + "){}"
		var expects []string
		if tc.basis == "method_name_set" {
			expects = []string{"speculative method_name_set Worker Service"}
		} else if tc.basis != "" {
			expects = []string{"constrained " + tc.basis + " Worker Service", "constrained method_signature " + target + " " + origin}
			if tc.embedded {
				expects = append(expects, "constrained value_method_set Worker Base")
			}
			if tc.promoted {
				expects = append(expects, "constrained value_method_set Unit Service")
			}
		}
		out = append(out, fixture{"contracts", tc.name, []cg.Document{api, document("api/worker.go", "package api;"+impl)}, expects, checkContracts})
		for _, arg := range []string{"Worker{}", "&Worker{}"} {
			expected := []string{"constrained receiver_type Use " + origin}
			if tc.embedded {
				expected[0] = "constrained inherited_method Use " + origin
			}
			if tc.basis == "value_method_set" || tc.pointer && strings.HasPrefix(arg, "&") {
				expected = append(expected, "speculative interface_argument Use "+target)
			}
			docs := []cg.Document{api, document("main/worker.go", "package main;"+impl), document("main/main.go", "package main;import \"example.org/api\";func Setup(){api.Use("+arg+")}")}
			out = append(out, fixture{"dispatch", tc.name + "/" + arg, docs, expected, checkDispatch})
		}
	}
	return out
}
