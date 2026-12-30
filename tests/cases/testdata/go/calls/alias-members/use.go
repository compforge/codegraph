package app

func Run(o Owner) int {
	o.Save()
	return o.ID
}

func Separate(d Defined) int {
	d.Save() // A defined type has the fields but not the methods of Owner.
	return d.ID
}

type Pair struct {
	Owner
	Other
}

func Ambiguous(p Pair) {
	p.Save() // Both embedded types provide Save at the same depth.
}
