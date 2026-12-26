package app

import "example.org/demo/lib"

func Use(q lib.Queue) {
	q.Send()
	_, Send := q, q.Send
	Send()
	copy := Send
	copy()
	dispatch := lib.Queue.Send
	dispatch(q)
}
