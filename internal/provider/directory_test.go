package provider

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"testing"
)

// Insert a ZIP64 end record and locator without building a large archive.
func zip64Archive(raw []byte, marked bool) []byte {
	order := binary.LittleEndian
	body := raw[:len(raw)-22]
	end := bytes.Clone(raw[len(body):])
	var wide [76]byte
	copy(wide[:], "PK\x06\x06")
	order.PutUint64(wide[4:], 44)
	wide[12], wide[14] = 45, 45
	order.PutUint64(wide[24:], uint64(order.Uint16(end[8:])))
	order.PutUint64(wide[32:], uint64(order.Uint16(end[10:])))
	order.PutUint64(wide[40:], uint64(order.Uint32(end[12:])))
	order.PutUint64(wide[48:], uint64(order.Uint32(end[16:])))
	copy(wide[56:], "PK\x06\x07")
	order.PutUint64(wide[64:], uint64(len(body)))
	order.PutUint32(wide[72:], 1)
	if marked {
		order.PutUint32(end[8:], math.MaxUint32)
	}
	return bytes.Join([][]byte{body, wide[:], end}, nil)
}

func TestDirectoryLimits(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, member := range []string{name, "CIK0000000002.json"} {
		_, err := w.CreateHeader(&zip.FileHeader{Name: member, Extra: []byte{2, 0, 0, 0}, Comment: "test"})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	const size = uint64(2 * (46 + len(name) + 4 + 4))
	for _, data := range [][]byte{raw, zip64Archive(raw, true)} {
		for _, tc := range []struct {
			records, bytes uint64
			want           error
		}{
			{2, size, nil},
			{1, size, errDirectory},
			{2, size - 1, errDirectory},
		} {
			r := stageReader{ReaderAt: bytes.NewReader(data)}
			if err := r.directory(t.Context(), int64(len(data)), tc.records, tc.bytes); !errors.Is(err, tc.want) {
				t.Errorf("archive length %d, limits %+v: %v", len(data), tc, err)
			}
		}
	}
}

func TestDirectoryMissingSpan(t *testing.T) {
	// A valid ZIP64 footer cannot account for directory bytes absent from
	// the staged file, even if both declarations are within the limits.
	raw := zip64Archive([]byte(archive(t)), true)
	order := binary.LittleEndian
	order.PutUint64(raw[24:], 100_000)
	order.PutUint64(raw[32:], 100_000)
	order.PutUint64(raw[40:], 8_000_000)
	order.PutUint32(raw[76+12:], 8_000_000)
	if err := visitArchive(t.Context(), bytes.NewReader(raw), int64(len(raw)), nil, nil); !errors.Is(err, errDirectory) {
		t.Fatalf("expected preflight rejection, got %v", err)
	}
}

func TestDirectoryRejectsInconsistentMetadata(t *testing.T) {
	order := binary.LittleEndian
	raw := []byte(archive(t, name, "one", "CIK0000000002.json", "two"))
	stop := len(raw) - 22
	start := int(order.Uint32(raw[stop+16:]))
	wide := zip64Archive(raw, true)
	reject := func(t *testing.T, data []byte) {
		t.Helper()
		r := stageReader{ReaderAt: bytes.NewReader(data)}
		if err := r.directory(t.Context(), int64(len(data)), 10, 1024); !errors.Is(err, errDirectory) {
			t.Fatalf("expected invalid directory, got %v", err)
		}
	}
	reject(t, []byte(archive(t)))
	reject(t, wide[stop+55:]) // Too short to contain the ZIP64 record.
	for label, mutate := range map[string]func([]byte){
		"disk":            func(b []byte) { b[stop+4]++ },
		"directory disk":  func(b []byte) { b[stop+6]++ },
		"per-disk count":  func(b []byte) { b[stop+8]++ },
		"hidden record":   func(b []byte) { b[stop+8], b[stop+10] = 1, 1 },
		"missing record":  func(b []byte) { b[stop+8], b[stop+10] = 3, 3 },
		"short span":      func(b []byte) { b[stop+12]-- },
		"offset":          func(b []byte) { b[stop+16]++ },
		"missing locator": func(b []byte) { order.PutUint32(b[stop+8:], math.MaxUint32) },
		"member disk":     func(b []byte) { b[start+34]++ },
		"short name":      func(b []byte) { b[start+28]-- },
		"long extra":      func(b []byte) { order.PutUint16(b[start+30:], math.MaxUint16) },
		"short comment":   func(b []byte) { b[stop-46-len(name)+32]++ },
	} {
		t.Run(label, func(t *testing.T) {
			data := bytes.Clone(raw)
			mutate(data)
			reject(t, data)
		})
	}
	for label, mutate := range map[string]func([]byte){
		"signature":       func(b []byte) { b[0]++ },
		"record length":   func(b []byte) { b[4]++ },
		"disk":            func(b []byte) { b[16]++ },
		"directory disk":  func(b []byte) { b[20]++ },
		"per-disk count":  func(b []byte) { b[24]++ },
		"hidden record":   func(b []byte) { b[24], b[32] = 1, 1 },
		"classic count":   func(b []byte) { order.PutUint16(b[76+8:], 1) },
		"classic size":    func(b []byte) { b[76+12]++ },
		"classic offset":  func(b []byte) { b[76+16]++ },
		"locator disk":    func(b []byte) { b[60]++ },
		"locator offset":  func(b []byte) { b[64]-- },
		"locator overlap": func(b []byte) { b[64]++ },
		"locator disks":   func(b []byte) { b[72]++ },
		"oversized offset": func(b []byte) {
			order.PutUint32(b[76+16:], math.MaxUint32)
			order.PutUint64(b[48:], math.MaxUint64)
		},
	} {
		t.Run("ZIP64/"+label, func(t *testing.T) {
			data := bytes.Clone(wide)
			mutate(data[stop:])
			reject(t, data)
		})
	}
}

func TestDirectoryImport(t *testing.T) {
	raw := []byte(archive(t, name, "one", "CIK0000000002.json", "two"))
	for _, data := range [][]byte{raw, zip64Archive(raw, true), zip64Archive(raw, false)} {
		var got bytes.Buffer
		err := visitArchive(t.Context(), bytes.NewReader(data), int64(len(data)), map[string][]int{id: {1}}, func(_ string, r io.Reader) error {
			_, err := got.ReadFrom(r)
			return err
		})
		if err != nil || got.String() != "one" {
			t.Fatal(got.String(), err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := visitArchive(ctx, bytes.NewReader(raw), int64(len(raw)), map[string][]int{id: {1}}, func(_ string, _ io.Reader) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDirectoryMalformedMemberExtra(t *testing.T) {
	// The record fits the directory, but its ZIP64 extra field lacks the
	// compressed size. Leave member decoding to archive/zip.
	raw := []byte(archive(t, name, "doc"))
	order := binary.LittleEndian
	header := raw[order.Uint32(raw[len(raw)-6:]) : len(raw)-22]
	order.PutUint32(header[20:], math.MaxUint32)
	header[28] -= 4
	header[30] = 4
	order.PutUint32(header[len(header)-4:], 1)
	if err := visitArchive(t.Context(), bytes.NewReader(raw), int64(len(raw)), nil, nil); err == nil || err.Error() != "corrupt SEC archive" {
		t.Fatal(err)
	}
}

type brokenDirectory struct {
	io.ReaderAt
	offset int64
	err    error
}

func (r brokenDirectory) ReadAt(p []byte, off int64) (int, error) {
	if off == r.offset {
		n, _ := r.ReaderAt.ReadAt(p[:8], off)
		return n, r.err
	}
	return r.ReaderAt.ReadAt(p, off)
}

func TestDirectoryReadFailures(t *testing.T) {
	raw := []byte(archive(t, name, "doc"))
	start := int64(binary.LittleEndian.Uint32(raw[len(raw)-6:]))
	for _, cause := range []error{io.EOF, os.ErrClosed} {
		r := brokenDirectory{bytes.NewReader(raw), start, cause}
		err := visitArchive(t.Context(), r, int64(len(raw)), nil, nil)
		if errors.Is(cause, io.EOF) {
			if !errors.Is(err, errDirectory) || errors.Is(err, ErrStorage) {
				t.Fatal("truncated directory", err)
			}
		} else if !errors.Is(err, ErrStorage) || !errors.Is(err, cause) {
			t.Fatal("local read failure", err)
		}
	}
}
