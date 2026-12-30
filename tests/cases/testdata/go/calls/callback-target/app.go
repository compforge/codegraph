package app

func invoke(fn func()) { fn() }

func save() {}
func Run()  { invoke(save) }

func Open(cb func()) { cb() }
