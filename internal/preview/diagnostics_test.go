package preview

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

type previewDiagnosticRecord struct {
	host    string
	kind    ports.DiagnosticTrafficKind
	bytes   int
	blocked time.Duration
}

type previewDiagnostics struct {
	records []previewDiagnosticRecord
}

func (r *previewDiagnostics) RecordTraffic(
	host string, kind ports.DiagnosticTrafficKind, bytes int, blocked time.Duration,
) {
	r.records = append(r.records, previewDiagnosticRecord{host: host, kind: kind, bytes: bytes, blocked: blocked})
}
func (r *previewDiagnostics) RecordCollection(string, time.Duration)              {}
func (r *previewDiagnostics) RecordPropagation(string, time.Duration)             {}
func (r *previewDiagnostics) RecordTaskConflict(ports.DiagnosticTaskAction, bool) {}

func TestMeasuredPreviewConnCountsWrittenBytes(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	recorder := &previewDiagnostics{}
	measured := measurePreviewConn(left, "builder", recorder)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4)
		_, _ = io.ReadFull(right, buf)
	}()

	n, err := measured.Write([]byte("abcd"))
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	<-done
	require.Len(t, recorder.records, 1)
	got := recorder.records[0]
	assert.Equal(t, "builder", got.host)
	assert.Equal(t, ports.DiagnosticPreview, got.kind)
	assert.Equal(t, 4, got.bytes)
}

type diagnosticFile struct {
	readErr error
	data    []byte
	offset  int64
}

func (f *diagnosticFile) Read(p []byte) (int, error) {
	if f.readErr != nil {
		return 0, f.readErr
	}
	if f.offset >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[f.offset:])
	f.offset += int64(n)
	return n, nil
}
func (f *diagnosticFile) ReadAt(p []byte, at int64) (int, error) {
	if at >= int64(len(f.data)) {
		return 0, io.EOF
	}
	n := copy(p, f.data[at:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}
func (f *diagnosticFile) Seek(offset int64, whence int) (int64, error) {
	if whence == io.SeekStart {
		f.offset = offset
	}
	return f.offset, nil
}
func (f *diagnosticFile) Close() error { return nil }

func TestMeasuredPreviewFileCountsReadBytes(t *testing.T) {
	recorder := &previewDiagnostics{}
	file := measurePreviewFile(&diagnosticFile{data: []byte("abcdef")}, "builder", recorder)
	buf := make([]byte, 3)

	n, err := file.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	n, err = file.ReadAt(buf, 3)
	require.NoError(t, err)
	assert.Equal(t, 3, n)

	require.Len(t, recorder.records, 2)
	for _, got := range recorder.records {
		assert.Equal(t, "builder", got.host)
		assert.Equal(t, ports.DiagnosticPreview, got.kind)
		assert.Equal(t, 3, got.bytes)
	}
}

func TestMeasuredPreviewFileCountsErroredReadsAsZeroBytes(t *testing.T) {
	recorder := &previewDiagnostics{}
	file := measurePreviewFile(&diagnosticFile{readErr: errors.New("lost")}, "builder", recorder)
	_, err := file.Read(make([]byte, 1))
	require.Error(t, err)
	require.Len(t, recorder.records, 1)
	assert.Zero(t, recorder.records[0].bytes)
}

func TestMeasuredPreviewConnForwardsConnectionMethods(t *testing.T) {
	left, right := net.Pipe()
	defer right.Close()
	measured := measurePreviewConn(left, "builder", &previewDiagnostics{})

	deadline := time.Now().Add(time.Second)
	assert.NotNil(t, measured.LocalAddr())
	assert.NotNil(t, measured.RemoteAddr())
	assert.NoError(t, measured.SetDeadline(deadline))
	assert.NoError(t, measured.SetReadDeadline(deadline))
	assert.NoError(t, measured.SetWriteDeadline(deadline))
	assert.NoError(t, measured.Close())
}

func TestMeasuredPreviewFileForwardsSeekAndClose(t *testing.T) {
	file := measurePreviewFile(&diagnosticFile{data: []byte("abcdef")}, "builder", &previewDiagnostics{})

	at, err := file.Seek(2, io.SeekStart)
	require.NoError(t, err)
	assert.Equal(t, int64(2), at)
	assert.NoError(t, file.Close())
}

func TestMeasurePreviewWrappersReturnTheOriginalWithoutARecorder(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	assert.Equal(t, left, measurePreviewConn(left, "builder", nil))

	file := &diagnosticFile{}
	assert.Equal(t, fileReader(file), measurePreviewFile(file, "builder", nil))
}
