package demo

type Item struct{}

func (Item) Save() {}

func Entry() {
	for _, row := range []struct{ Item Item }{{Item: Item{}}} {
		row.Item.Save()
	}
}
