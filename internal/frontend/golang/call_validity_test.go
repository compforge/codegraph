package golang

import "testing"

// +case=Errors in result context, nested bodies, and sibling operands
// have different implications for a direct call within the same view.
// +link=component://docs/frontend/go.md#语言能力与限制
func TestGoSDKCallValidity(t *testing.T) {
	const source = `package p
func Use[T ~int8,V any](f func(),a,b T,v V){}
func Count(f func(),a uint8,b int){}
func Partial[T any](x Missing[T], n int){}
func Nested[T any](x map[int][]Missing[T]){}
func Pair[T any](a,b []T){}
func Dependent[T any,S ~[]T](a,b S){}
func Mixed[T,U any](x Missing[T],a,b []U){}
func Bound[T Missing](a,b T){}
func Constrained[T ~[]Missing](a,b T){}
func Wrapped[T ~[]Missing](a,b []T){}
func Values(int)[]int{return nil}
type S struct{}
func (S) Apply(f func(), n uint8){}
func (S) Incomplete(f func(), n Missing[int]){}
func Run(){}
func Number(int)int{return 0}
func Boot(){
	s:=S{}
	s.Apply(Run,200+100)
	s.Incomplete(Run,missing)
	s.Incomplete(false,missing)
	bound:=s.Apply
	bound(Run,1)
	bound(Run,missing)
	Use(Run,1,int8(2),0)
	Use(Run,1,int8(2),missing)
	Use(missing,1,int8(2),0)
	Use(Run,1,false,0)
	Use(Run,int(1),int(2),missing)
	Use[Missing](Run,1,2,0)
	Use[int,int](Run,1,2,missing)
	Use[int8,int,int](Run,1,2,0)
	_=Count(Run,0,0)
	Count(func(){missing()},0,0)
	Count(Run,0,Number(missing))
	Count(Run,Number(missing),0)
	Count(Run,200+100,missing)
	Count(Run,1)
	Partial([]int{1},0)
	Partial([]int{1},false)
	Nested(map[int][][]int{})
	Pair([]int{},[]string{})
	Dependent([]int{},[]string{})
	Mixed(1,[]int{},[]string{})
	Bound(nil,nil)
	Bound(1,false)
	Constrained([]int{},[]string{})
	Constrained([]int{},Values(missing))
	Constrained([]string{},Values(missing))
	Constrained(Values(missing),[]string{})
	Wrapped([][]int{},[][]string{})
	Constrained(nil,nil)
}`
	c, view := testChecker(t, map[string]string{"a.go": source})
	c.loader().check(view)
	want := map[string]callValidity{
		"s.Apply(Run,200+100)":           callRejected,
		"s.Incomplete(Run,missing)":      callUnknown,
		"s.Incomplete(false,missing)":    callRejected,
		"bound(Run,1)":                   callAccepted,
		"bound(Run,missing)":             callUnknown,
		"Use(Run,1,int8(2),0)":           callAccepted,
		"Use(Run,1,int8(2),missing)":     callUnknown,
		"Use(missing,1,int8(2),0)":       callUnknown,
		"Use(Run,1,false,0)":             callRejected,
		"Use(Run,int(1),int(2),missing)": callRejected,
		"Use[Missing](Run,1,2,0)":        callUnknown,
		"Use[int,int](Run,1,2,missing)":  callRejected,
		"Use[int8,int,int](Run,1,2,0)":   callRejected,
		"Count(Run,0,0)":                 callAccepted,
		"Count(func(){missing()},0,0)":   callUnknown,
		"Count(Run,0,Number(missing))":   callUnknown,
		"Count(Run,Number(missing),0)":   callRejected,
		"Count(Run,200+100,missing)":     callRejected,
		"Partial([]int{1},0)":            callUnknown,
		"Partial([]int{1},false)":        callRejected,
		"Nested(map[int][][]int{})":      callUnknown,
		"Mixed(1,[]int{},[]string{})":    callRejected,
		"Dependent([]int{},[]string{})":  callRejected,
		"Pair([]int{},[]string{})":       callRejected,
		"Count(Run,1)":                   callRejected,

		"Bound(nil,nil)":                          callUnknown,
		"Bound(1,false)":                          callRejected,
		"Constrained([]int{},[]string{})":         callRejected,
		"Constrained([]int{},Values(missing))":    callUnknown,
		"Constrained([]string{},Values(missing))": callRejected,
		"Constrained(Values(missing),[]string{})": callRejected,
		"Wrapped([][]int{},[][]string{})":         callRejected,
		"Constrained(nil,nil)":                    callUnknown,
	}
	for site, app := range c.applications {
		expr := source[site.Start:site.End]
		if expected, ok := want[expr]; ok {
			if app.validity != expected {
				t.Errorf("%s validity=%d want %d", expr, app.validity, expected)
			}
			delete(want, expr)
		}
	}
	if len(want) > 0 {
		t.Fatalf("unchecked calls %v", want)
	}
}
