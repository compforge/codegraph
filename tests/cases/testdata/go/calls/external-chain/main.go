package demo

import "net/http"

type Local struct{}

func (Local) Get(string) string { return "" }

func LocalCall(l Local) string {
	return l.Get("key")
}

func Entry(r *http.Request) {
	q := r.URL.Query()
	_ = q.Get("key")
}
