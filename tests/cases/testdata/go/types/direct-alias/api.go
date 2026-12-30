package api

import "example.org/types/model"

type Item = model.Entry
type Record = (Item)
type Defined Item
type Pointer = *Item
type Wrapped = model.Box[Item]
