package app

import (
	_ "example.org/demo/init"
	"example.org/demo/store"
)

func Run() {
	store.Save()
}
