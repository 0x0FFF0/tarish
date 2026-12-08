package pool

const (
	// RelayBufferSize is the default per-direction buffer size used by Relay.
	RelayBufferSize = 32 * 1024

	// UpstreamReadSize is the read batch for the server's upstream→client
	// direction. The official snell-server reads upstream in 256 KiB batches
	// (measured: every bulk batch on the wire sums to exactly 262144 bytes),
	// and the v6 chunked writer turns each batch into floor(256K/cap) full
	// frames plus one flush frame, so matching it keeps the frame-size
	// distribution identical. Only RelayHalfClose's response direction uses
	// it; it must be paired with readerOnly/writerOnly wrappers, otherwise
	// io.CopyBuffer hands off to TCPConn.WriteTo and reads 32 KiB anyway.
	UpstreamReadSize = 256 * 1024
)

func Get(size int) []byte {
	return defaultAllocator.Get(size)
}

func Put(buf []byte) error {
	return defaultAllocator.Put(buf)
}
