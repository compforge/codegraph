package golang

import "testing"

// +case=Errors in result context, nested bodies, and sibling operands
// have different implications for a direct call within the same view.
// +link=component://docs/languages.md#go
func TestGoSDKCallValidity(t *testing.T) {
	const source = `package p
func Use[T ~int8,V any](f func(),a,b T,v V){}
func Count(f func(),a uint8,b int){}
func Run(){}
func Number(int)int{return 0}
func Boot(){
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
}`
	c, view := testChecker(t, map[string]string{"a.go": source})
	c.check(view)
	want := map[string]callValidity{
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
		"Count(Run,1)":                   callRejected,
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
