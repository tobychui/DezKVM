package winusb

/*
	udf.go - finds the files in an image

	The images of Windows use UDF 1.02, because older formats have no files
	above 4 GB. Only what these images need is supported: one partition on a
	disc that was written once. The numbers are those of ECMA-167.

	An image may come from anywhere, so every length is checked.
*/

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	sectorSize = 2048 // of a disc

	maxFiles     = 100_000
	maxDepth     = 32
	maxFolder    = 16 << 20 // bytes
	maxFolders   = 64 << 20 // all together
	maxExtents   = 10_000
	extentLength = 1<<30 - 1 // the two bits above say what kind it is
)

// Tags of the descriptors
const (
	tagAnchor       = 2
	tagPartition    = 5
	tagVolume       = 6
	tagEnd          = 8
	tagFileSet      = 256
	tagName         = 257
	tagMoreExtents  = 258
	tagFile         = 261
	tagExtendedFile = 266
)

var (
	errNoUDF       = errors.New("this is not a UDF image")
	errUnsupported = errors.New("this kind of UDF is not supported")
)

// extent is a part of the image.
type extent struct{ at, size int64 }

// entry is a file or folder of the image.
type entry struct {
	path    string // with slashes, without one at the start
	folder  bool
	time    time.Time
	size    int64
	extents []extent // where the content is, in order
	inside  []byte   // the content of a very small file
}

type udf struct {
	r         io.ReaderAt
	label     string
	partition int64 // where it starts
	entries   []entry
	seen      map[uint32]bool // folders, against loops
	folders   int64           // bytes that were read
}

var le = binary.LittleEndian

// readUDF lists all files and folders of an image. Folders come before what
// is in them.
func readUDF(r io.ReaderAt) (*udf, error) {
	u := &udf{r: r, seen: map[uint32]bool{}}
	anchor, err := u.descriptor(256*sectorSize, tagAnchor)
	if err != nil {
		return nil, errNoUDF
	}
	fileSet, found := uint32(0), 0
	at, n := int64(le.Uint32(anchor[20:]))*sectorSize, min(le.Uint32(anchor[16:])/sectorSize, 256)
	for ; n > 0; n, at = n-1, at+sectorSize {
		d, err := u.descriptor(at, 0)
		if err != nil {
			return nil, err
		}
		tag := le.Uint16(d)
		if tag == tagEnd {
			break
		}
		if tag == tagPartition && u.partition == 0 {
			u.partition = int64(le.Uint32(d[188:])) * sectorSize
			found++
		}
		if tag == tagVolume && u.label == "" {
			if le.Uint32(d[212:]) != sectorSize || le.Uint32(d[268:]) != 1 || d[440] != 1 {
				return nil, errUnsupported
			}
			u.label = text(d[84:][:min(int(d[84+127]), 127)])
			fileSet = le.Uint32(d[252:])
			found++
		}
	}
	if found != 2 {
		return nil, errNoUDF
	}
	d, err := u.descriptor(u.block(fileSet), tagFileSet)
	if err != nil {
		return nil, err
	}
	root, err := u.file(le.Uint32(d[404:]))
	if err != nil {
		return nil, err
	}
	return u, u.folder(root, le.Uint32(d[404:]), "", 0)
}

func (u *udf) block(n uint32) int64 { return u.partition + int64(n)*sectorSize }

func (u *udf) read(at int64, size int64) ([]byte, error) {
	b := make([]byte, size)
	if n, err := u.r.ReadAt(b, at); int64(n) < size {
		if err == io.EOF {
			err = errIncomplete
		}
		return nil, err
	}
	return b, nil
}

// descriptor reads a sector that has to start with a tag, any if it is 0.
func (u *udf) descriptor(at int64, tag uint16) ([]byte, error) {
	d, err := u.read(at, sectorSize)
	if err != nil {
		return nil, err
	}
	sum := byte(0)
	for i, b := range d[:16] {
		if i != 4 {
			sum += b
		}
	}
	if got := le.Uint16(d); sum != d[4] || tag != 0 && got != tag {
		return nil, fmt.Errorf("the image is damaged: found %d instead of %d at %d", got, tag, at)
	}
	return d, nil
}

// file reads what is known about a file: everything but its name.
func (u *udf) file(block uint32) (e entry, err error) {
	d, err := u.descriptor(u.block(block), 0)
	if err != nil {
		return e, err
	}
	head, changed := 0, 0
	switch le.Uint16(d) {
	case tagFile:
		head, changed = 176, 84
	case tagExtendedFile:
		head, changed = 216, 92
	default:
		return e, errors.New("the image is damaged: a file is missing")
	}
	e.size = int64(le.Uint64(d[56:]))
	e.time = timestamp(d[changed:])
	e.folder = d[27] == 4
	extra, list := uint64(le.Uint32(d[head-8:])), uint64(le.Uint32(d[head-4:]))
	if uint64(head)+extra+list > sectorSize || e.size < 0 {
		return e, errors.New("the image is damaged: a file has a wrong length")
	}
	where := d[uint64(head)+extra:][:list]
	kind := le.Uint16(d[34:]) & 7
	if kind == 3 {
		if e.size > int64(len(where)) {
			return e, errors.New("the image is damaged: a file is too short")
		}
		e.inside = where[:e.size]
		return e, nil
	}
	return e, u.extents(&e, where, kind)
}

// extents finds out where the content of a file is.
func (u *udf) extents(e *entry, where []byte, kind uint16) error {
	step := map[uint16]int{0: 8, 1: 16}[kind]
	if step == 0 {
		return errUnsupported
	}
	left := e.size
	for n := 0; len(where) >= step && left > 0; n++ {
		length, block := le.Uint32(where), le.Uint32(where[4:])
		where = where[step:]
		size, at := int64(length&extentLength), u.block(block)
		if n > maxExtents {
			return errors.New("a file has too many parts")
		}
		if length>>30 == 3 { // the list goes on there
			d, err := u.descriptor(at, tagMoreExtents)
			if err != nil {
				return err
			}
			where = d[24:][:min(le.Uint32(d[20:]), sectorSize-24)]
			continue
		}
		if length>>30 != 0 {
			return errors.New("a file has gaps, which is not supported")
		}
		if size == 0 {
			break
		}
		size = min(size, left)
		left -= size
		if last := len(e.extents) - 1; last >= 0 && e.extents[last].at+e.extents[last].size == at {
			e.extents[last].size += size
		} else {
			e.extents = append(e.extents, extent{at, size})
		}
	}
	if left > 0 {
		return errors.New("the image is damaged: a part of a file is missing")
	}
	return nil
}

func (u *udf) content(e entry) ([]byte, error) {
	if u.folders += e.size; e.size > maxFolder || u.folders > maxFolders {
		return nil, errors.New("a folder is too large")
	}
	if e.inside != nil {
		return e.inside, nil
	}
	all := make([]byte, 0, e.size)
	for _, x := range e.extents {
		b, err := u.read(x.at, x.size)
		if err != nil {
			return nil, err
		}
		all = append(all, b...)
	}
	return all, nil
}

// folder adds everything in a folder to the entries.
func (u *udf) folder(e entry, block uint32, path string, depth int) error {
	if !e.folder || u.seen[block] || depth > maxDepth {
		return errors.New("the image is damaged: its folders are wrong")
	}
	u.seen[block] = true
	list, err := u.content(e)
	if err != nil {
		return err
	}
	for len(list) >= 38 {
		flags, name := list[18], int(list[19])
		icb, skip := le.Uint32(list[24:]), int(le.Uint16(list[36:]))
		size := (38 + skip + name + 3) &^ 3
		if le.Uint16(list) != tagName || 38+skip+name > len(list) {
			return errors.New("the image is damaged: a file name is wrong")
		}
		id := text(list[38+skip:][:name])
		list = list[min(size, len(list)):]
		if flags&(4|8) != 0 { // deleted, or the folder above
			continue
		}
		child, err := u.file(icb)
		if err != nil {
			return err
		}
		if id = cleanName(id); id == "" {
			return errors.New("the image is damaged: a file has no name")
		}
		child.path = path + id
		if u.entries = append(u.entries, child); len(u.entries) > maxFiles {
			return errors.New("the image has too many files")
		}
		if child.folder {
			if err := u.folder(child, icb, child.path+"/", depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// cleanName replaces what a FAT32 name must not have.
func cleanName(name string) string {
	return strings.TrimRight(strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`"*/:<>?\|`, r) {
			return '_'
		}
		return r
	}, name), ". ")
}

// text decodes a name. The first byte tells how many bits a character has.
func text(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	units := []uint16{}
	if b[0] == 16 {
		for b = b[1:]; len(b) >= 2; b = b[2:] {
			units = append(units, binary.BigEndian.Uint16(b))
		}
	} else {
		for _, c := range b[1:] {
			units = append(units, uint16(c))
		}
	}
	return string(utf16.Decode(units))
}

func timestamp(b []byte) time.Time {
	return time.Date(int(int16(le.Uint16(b[2:]))), time.Month(b[4]), int(b[5]), int(b[6]), int(b[7]), int(b[8]), 0, time.UTC)
}
