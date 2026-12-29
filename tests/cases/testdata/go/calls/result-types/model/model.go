package model

type Label string

func (Label) Good() bool { return true }

type Row struct{ Value int }
type Other struct{ Value int }
