from model import Stream
from reader import open_stream


def process():
    stream = open_stream()
    try:
        return 1
    finally:
        stream.close()


def finish(stream: Stream | None):
    return stream.close() if stream is not None else None


def uncertain(stream: Stream | None):
    if stream is None:
        stream.close()
