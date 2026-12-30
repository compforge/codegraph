package app

import "example.org/alias/model"

type Account = model.User
type Owner = Account
type Defined Owner

type Other struct{}

func (Other) Save() {}
