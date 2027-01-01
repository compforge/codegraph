package app

import (
	"example.org/app/audit"
	db "example.org/app/store"
)

type client = db.Client

func open() client { return db.Client{} }
func Save()        { audit.Check() }
