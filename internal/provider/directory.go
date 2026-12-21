package provider

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
)

var errDirectory = errors.New("invalid SEC archive directory")

// SEC archives are single disk with no archive comment. Require the directory
// to end exactly at its footer so archive/zip cannot infer another base offset.
func (r *stageReader) directory(ctx context.Context, n int64, maxRecords, maxBytes uint64) error {
	var end [22]byte
	order := binary.LittleEndian
	if n < 22 || n > maxArchive {
		return errDirectory
	}
	stop := n - 22
	if _, err := r.ReadAt(end[:], stop); err != nil || string(end[:4]) != "PK\x05\x06" ||
		order.Uint32(end[4:]) != 0 || order.Uint16(end[20:]) != 0 {
		return errDirectory
	}
	onDisk := uint64(order.Uint16(end[8:]))
	count := uint64(order.Uint16(end[10:]))
	size := uint64(order.Uint32(end[12:]))
	offset := uint64(order.Uint32(end[16:]))
	marked := count == math.MaxUint16 || size == math.MaxUint32 || offset == math.MaxUint32
	if marked || offset+size != uint64(stop) {
		var locator [20]byte
		var wide [56]byte
		loc := stop - 20
		if loc < 56 {
			return errDirectory
		}
		if _, err := r.ReadAt(locator[:], loc); err != nil || string(locator[:4]) != "PK\x06\x07" ||
			order.Uint32(locator[4:]) != 0 || order.Uint32(locator[16:]) != 1 {
			return errDirectory
		}
		pos := order.Uint64(locator[8:])
		if pos > maxArchive || int64(pos) > loc-56 {
			return errDirectory
		}
		if _, err := r.ReadAt(wide[:], int64(pos)); err != nil || string(wide[:4]) != "PK\x06\x06" ||
			order.Uint64(wide[4:]) != uint64(loc)-pos-12 || order.Uint64(wide[16:]) != 0 {
			return errDirectory
		}

		// Each classic field must either agree with ZIP64 or be saturated.
		if onDisk != math.MaxUint16 && onDisk != order.Uint64(wide[24:]) ||
			count != math.MaxUint16 && count != order.Uint64(wide[32:]) ||
			size != math.MaxUint32 && size != order.Uint64(wide[40:]) ||
			offset != math.MaxUint32 && offset != order.Uint64(wide[48:]) {
			return errDirectory
		}
		if !marked {
			r.zip64Marker = stop + 10
		}
		stop = int64(pos)
		onDisk, count = order.Uint64(wide[24:]), order.Uint64(wide[32:])
		size, offset = order.Uint64(wide[40:]), order.Uint64(wide[48:])
	}

	// Bound both operands before adding untrusted ZIP64 values.
	if count == 0 || count != onDisk || count > maxRecords || size > maxBytes || count > size/46 ||
		size > maxArchive || offset > maxArchive || int64(offset)+int64(size) != stop {
		return errDirectory
	}
	return checkRecords(ctx, io.NewSectionReader(r, int64(offset), int64(size)), count)
}

// archive/zip reads until a bad header and only compares the low 16 count
// bits. Walk exactly the budgeted records first with one fixed-size buffer.
func checkRecords(ctx context.Context, section *io.SectionReader, count uint64) error {
	r := bufio.NewReaderSize(section, 64<<10)
	remaining := section.Size()
	var header [46]byte
	order := binary.LittleEndian
	for range count {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(r, header[:]); err != nil || string(header[:4]) != "PK\x01\x02" || order.Uint16(header[34:]) != 0 {
			return errDirectory
		}
		// Name, extra field and file comment lengths are independent uint16s.
		skip := int(order.Uint16(header[28:])) + int(order.Uint16(header[30:])) + int(order.Uint16(header[32:]))
		if _, err := r.Discard(skip); err != nil {
			return errDirectory
		}
		remaining -= int64(len(header) + skip)
	}
	if remaining != 0 {
		return errDirectory
	}
	return nil
}
