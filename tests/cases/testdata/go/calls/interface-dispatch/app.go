package app

type A struct{}
type B struct{}

func (A) Send() {}
func (B) Send() {}

func Boot() {
	Apply[Sink](A{}, B{})
}
