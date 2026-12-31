package app

type Sink interface{ Send() }

func Apply[T Sink](first, second T) {
	second.Send()
}
