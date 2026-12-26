package app

type Base interface{ Run() }
type Mid interface{ Base }
type Child interface{ Mid }

func Entry(c Child) { c.Run() }
