package providers

import "io"

// maxResponseBody bounds how much of a provider answer is read. A provider
// that streams without end must not grow the adapter's memory.
const maxResponseBody = 1 << 20

// drain reads and discards the remainder of a response body so the transport
// can reuse the connection.
func drain(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxResponseBody))
	_ = body.Close()
}
