package convert

import (
	"bytes"
	"errors"
	"testing"
)

func TestStripC1(t *testing.T) {
	tests := []struct {
		name            string
		input           []byte
		expectedOutput  []byte
		expectedRemoved int64
		expectedError   error
	}{
		{
			name:            "ASCII intact",
			input:           []byte("Hello, World! 123"),
			expectedOutput:  []byte("Hello, World! 123"),
			expectedRemoved: 0,
		},
		{
			name:            "Latin-1 high bytes preserved (0xE3 ã)",
			input:           []byte("S\xe3o Paulo"),
			expectedOutput:  []byte("S\xe3o Paulo"),
			expectedRemoved: 0,
		},
		{
			name:            "C1 byte removed (0x8F)",
			input:           []byte("test\x8ffile"),
			expectedOutput:  []byte("testfile"),
			expectedRemoved: 1,
		},
		{
			name:            "Mixed C1 bytes and valid latin-1",
			input:           []byte("a\x80b\x9fc\xa0"),
			expectedOutput:  []byte("abc\xa0"),
			expectedRemoved: 2,
		},
		{
			name:            "All C1 range bytes 0x80 to 0x9F",
			input:           []byte("\x80\x90\x9f\xa0"),
			expectedOutput:  []byte("\xa0"),
			expectedRemoved: 3,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			removed, err := StripC1(&buf, bytes.NewReader(tc.input))
			if !errors.Is(err, tc.expectedError) {
				t.Fatalf("expected error %v, got %v", tc.expectedError, err)
			}
			if removed != tc.expectedRemoved {
				t.Errorf("expected removed %d, got %d", tc.expectedRemoved, removed)
			}
			if !bytes.Equal(buf.Bytes(), tc.expectedOutput) {
				t.Errorf("expected output %q, got %q", tc.expectedOutput, buf.Bytes())
			}
		})
	}
}

func TestStripC1_WriterError(t *testing.T) {
	errFail := errors.New("write error")
	mw := &failingWriter{err: errFail}
	_, err := StripC1(mw, bytes.NewReader([]byte("test\x8f")))
	if !errors.Is(err, errFail) {
		t.Errorf("expected write error %v, got %v", errFail, err)
	}
}

type failingWriter struct {
	err error
}

func (fw *failingWriter) Write(p []byte) (int, error) {
	return 0, fw.err
}
