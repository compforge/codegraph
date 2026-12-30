package app

type Row struct{}
type Draft struct{}

func (Row) Save()   {}
func (Draft) Save() {}

func Load() (Draft, Row) { return Draft{}, Row{} }
