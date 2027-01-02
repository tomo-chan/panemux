package preview

import (
	"net"
	"time"

	"panemux/internal/ports"
)

type measuredPreviewConn struct {
	conn     net.Conn
	recorder ports.DiagnosticsRecorder
	host     string
}

// measurePreviewConn times synchronous relay writes. It retains byte counts
// and durations only, never the copied bytes. The wrapper forwards net.Conn
// explicitly rather than embedding it so io.Copy cannot bypass Write through
// an optional ReaderFrom or WriterTo implementation on the underlying conn.
func measurePreviewConn(conn net.Conn, host string, recorder ports.DiagnosticsRecorder) net.Conn {
	if recorder == nil {
		return conn
	}
	return measuredPreviewConn{conn: conn, recorder: recorder, host: host}
}

func (c measuredPreviewConn) Read(p []byte) (int, error) {
	return c.conn.Read(p) //nolint:wrapcheck // transparent measurement wrapper around the connection
}

func (c measuredPreviewConn) Write(p []byte) (int, error) {
	started := time.Now()
	n, err := c.conn.Write(p)
	c.recorder.RecordTraffic(c.host, ports.DiagnosticPreview, n, time.Since(started))
	return n, err //nolint:wrapcheck // transparent measurement wrapper around the connection
}

func (c measuredPreviewConn) Close() error {
	return c.conn.Close() //nolint:wrapcheck // transparent measurement wrapper around the connection
}
func (c measuredPreviewConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c measuredPreviewConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }
func (c measuredPreviewConn) SetDeadline(at time.Time) error {
	return c.conn.SetDeadline(at) //nolint:wrapcheck // transparent measurement wrapper around the connection
}
func (c measuredPreviewConn) SetReadDeadline(at time.Time) error {
	return c.conn.SetReadDeadline(at) //nolint:wrapcheck // transparent measurement wrapper around the connection
}
func (c measuredPreviewConn) SetWriteDeadline(at time.Time) error {
	return c.conn.SetWriteDeadline(at) //nolint:wrapcheck // transparent measurement wrapper around the connection
}

type measuredPreviewFile struct {
	file     fileReader
	recorder ports.DiagnosticsRecorder
	host     string
}

// measurePreviewFile times SFTP file reads at the preview's transport seam.
func measurePreviewFile(file fileReader, host string, recorder ports.DiagnosticsRecorder) fileReader {
	if recorder == nil {
		return file
	}
	return measuredPreviewFile{file: file, recorder: recorder, host: host}
}

func (f measuredPreviewFile) Read(p []byte) (int, error) {
	started := time.Now()
	n, err := f.file.Read(p)
	f.recorder.RecordTraffic(f.host, ports.DiagnosticPreview, n, time.Since(started))
	return n, err //nolint:wrapcheck // transparent measurement wrapper around the file
}

func (f measuredPreviewFile) ReadAt(p []byte, at int64) (int, error) {
	started := time.Now()
	n, err := f.file.ReadAt(p, at)
	f.recorder.RecordTraffic(f.host, ports.DiagnosticPreview, n, time.Since(started))
	return n, err //nolint:wrapcheck // transparent measurement wrapper around the file
}

func (f measuredPreviewFile) Seek(offset int64, whence int) (int64, error) {
	return f.file.Seek(offset, whence) //nolint:wrapcheck // transparent measurement wrapper around the file
}
func (f measuredPreviewFile) Close() error {
	return f.file.Close() //nolint:wrapcheck // transparent measurement wrapper around the file
}
