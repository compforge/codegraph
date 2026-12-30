package model

type Entry struct{ ID int }
type Box[T any] struct{ Value T }
