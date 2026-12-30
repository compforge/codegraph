package app

func Run() {
	draft, row := Load()
	draft.Save()
	row.Save()
}
