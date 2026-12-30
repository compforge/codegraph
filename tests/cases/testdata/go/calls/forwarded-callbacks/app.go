package app

func skip() {}
func load() {}
func save() {}

func Read() {
	forward(skip, load)
	uncertain(load)
}

func Write(unknown func()) {
	forward(skip, save)
	uncertain(unknown)
}
