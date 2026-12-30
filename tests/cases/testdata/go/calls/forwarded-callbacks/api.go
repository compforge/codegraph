package app

func forward(first, second func()) { invoke(second) }

func invoke(cb func()) { cb() }

func uncertain(cb func()) { cb() }
