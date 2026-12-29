package winusb

/*
	wim.go - splits install.wim

	A file on FAT32 ends at 4 GB, and install.wim is often larger. Windows
	Setup also takes it in parts: install.swm, install2.swm and so on, each a
	WIM of its own with a header, some of the packed files and a table that
	says where they are.

	When the image comes from a browser, the table arrives last, long after
	the data is on the drive. So nothing is moved: a part gets the clusters
	that hold its files already, with a new header in front and a new table
	behind. Only what the first part must have, and clusters that belong to
	two parts, are copied.

	  install.wim   | header | file file file file file file | table |
	  install.swm   | header | lists of files | file file file | table |
	  install2.swm                     | header | file file file | table |
*/

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
)

const (
	wimHeader = 208
	wimEntry  = 50 // bytes in the table

	wimSpanned = 0x8 // flag of a WIM that is one of several parts

	// Flags of what is in a WIM
	wimFree     = 0x1
	wimMetadata = 0x2 // the names of the files, has to be in the first part
	wimPacked   = 0x4
	wimSolid    = 0x10

	maxTable = 64 << 20
)

// partSize is the size that the guide of Microsoft uses.
var partSize = int64(3800 << 20)

var errWIM = errors.New("the Windows files in the image are damaged")

// resource is a piece of a WIM: a file, the list of files or a table.
type resource struct {
	size, at, unpacked int64
	flags              byte
	rest               []byte // number of the part, users and SHA-1
}

func readResource(b []byte) resource {
	n := le.Uint64(b)
	return resource{size: int64(n & (1<<56 - 1)), flags: byte(n >> 56), at: int64(le.Uint64(b[8:])), unpacked: int64(le.Uint64(b[16:]))}
}

func (r resource) put(b []byte) {
	le.PutUint64(b, uint64(r.size)|uint64(r.flags)<<56)
	le.PutUint64(b[8:], uint64(r.at))
	le.PutUint64(b[16:], uint64(r.unpacked))
}

type wim struct {
	header, xml []byte
	lists       []resource // of the files, one for each edition
	files       []resource // in their order
}

// wimPart is what one part has of the files.
type wimPart struct {
	files       []resource
	first, last int64 // the clusters of the original file
}

func readWIM(r io.ReaderAt, size int64) (*wim, error) {
	read := func(at, n int64) ([]byte, error) {
		if at < 0 || n < 0 || n > maxTable || at > size-n {
			return nil, errWIM
		}
		b := make([]byte, n)
		_, err := r.ReadAt(b, at)
		return b, err
	}
	w := &wim{}
	var err error
	if w.header, err = read(0, wimHeader); err != nil {
		return nil, err
	}
	if string(w.header[:8]) != "MSWIM\x00\x00\x00" || le.Uint32(w.header[8:]) != wimHeader {
		return nil, errWIM
	}
	if le.Uint16(w.header[42:]) != 1 {
		return nil, errors.New("install.wim is only one of several parts")
	}
	table, xml := readResource(w.header[48:]), readResource(w.header[72:])
	if table.flags&wimPacked != 0 || xml.flags&wimPacked != 0 || table.size%wimEntry != 0 {
		return nil, errWIM
	}
	if w.xml, err = read(xml.at, xml.size); err != nil {
		return nil, err
	}
	all, err := read(table.at, table.size)
	if err != nil {
		return nil, err
	}
	for e := range slices.Chunk(all, wimEntry) {
		res := readResource(e)
		res.rest = e[24:]
		switch {
		case res.flags&wimFree != 0 || res.size == 0:
			continue
		case res.flags&wimSolid != 0:
			return nil, errors.New("install.wim is packed in a way that cannot be split")
		case res.at < wimHeader || res.size < 0 || res.at > size-res.size:
			return nil, errWIM
		case res.flags&wimMetadata != 0:
			w.lists = append(w.lists, res)
		default:
			w.files = append(w.files, res)
		}
	}
	if len(w.lists) == 0 || len(w.files) == 0 {
		return nil, errWIM
	}
	slices.SortStableFunc(w.files, func(a, b resource) int { return int(min(1, max(-1, a.at-b.at))) })
	return w, nil
}

func roundUp(n, to int64) int64 { return (n + to - 1) / to * to }

// front is how much of a part comes before its files.
func (w *wim) front(part int, cluster int64) int64 {
	size := cluster // for the header
	if part == 0 {
		for _, l := range w.lists {
			size += l.size
		}
	}
	return roundUp(size, cluster)
}

// split decides which files go into which part.
func (w *wim) split(cluster int64) ([]wimPart, error) {
	var parts []wimPart
	left, end := int64(0), int64(0)
	for _, f := range w.files {
		first, last := f.at/cluster, (f.at+f.size-1)/cluster
		need := max(0, last-end)*cluster + wimEntry
		if len(parts) == 0 || need > left {
			if len(parts) > 0 && first < end {
				return nil, errWIM // files on top of each other
			}
			left = partSize - w.front(len(parts), cluster) - int64(len(w.xml))
			if len(parts) == 0 {
				left -= int64(len(w.lists)) * wimEntry
			}
			parts = append(parts, wimPart{first: first})
			need = (last-first+1)*cluster + wimEntry
			if need > left {
				return nil, errors.New("install.wim has a file that is too large to split it")
			}
			end = last
		}
		p := &parts[len(parts)-1]
		p.files = append(p.files, f)
		left -= need
		end = max(end, last)
		p.last = end
	}
	return parts, nil
}

// tables returns the header of a part and what comes behind its files. at is
// where that begins.
func (w *wim) tables(parts []wimPart, n int, cluster, at int64, id [16]byte) (header, behind []byte) {
	add := func(r resource) {
		b := make([]byte, wimEntry)
		r.put(b)
		copy(b[24:], r.rest)
		le.PutUint16(b[24:], uint16(n+1))
		behind = append(behind, b...)
	}
	next := cluster
	if n == 0 {
		for _, l := range w.lists {
			l.at = next
			next += l.size
			add(l)
		}
	}
	for _, f := range parts[n].files {
		f.at += w.front(n, cluster) - parts[n].first*cluster
		add(f)
	}
	table := resource{size: int64(len(behind)), at: at, flags: wimMetadata}
	table.unpacked = table.size
	xml := resource{size: int64(len(w.xml)), at: at + table.size, unpacked: int64(len(w.xml)), flags: wimMetadata}
	behind = append(behind, w.xml...)

	header = slices.Clone(w.header)
	le.PutUint32(header[16:], le.Uint32(header[16:])|wimSpanned)
	copy(header[24:], id[:])
	le.PutUint16(header[40:], uint16(n+1))
	le.PutUint16(header[42:], uint16(len(parts)))
	table.put(header[48:])
	xml.put(header[72:])
	clear(header[96:148]) // nothing starts from it, and there are no checksums
	return header, behind
}

// splitWIM turns a file that is on the drive into its parts.
func (w *writer) splitWIM(file *node, base string) ([]*node, error) {
	v := w.volume
	start := v.at(file.runs[0].first)
	source := offsetReader{w, start}
	old, err := readWIM(source, file.size)
	if err != nil {
		return nil, err
	}
	parts, err := old.split(v.cluster)
	if err != nil {
		return nil, err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	nodes := []*node{}
	for n, p := range parts {
		part := &node{name: base + ".swm", time: file.time}
		if n > 0 {
			part.name = fmt.Sprintf("%s%d.swm", base, n+1)
		}
		front, middle := old.front(n, v.cluster), (p.last-p.first+1)*v.cluster
		header, behind := old.tables(parts, n, v.cluster, front+middle, id)

		// In front: the header, and in the first part the lists of files
		r, err := w.startFile(front)
		if err != nil {
			return nil, err
		}
		part.runs = append(part.runs, r)
		if err := w.write(header); err != nil {
			return nil, err
		}
		if n == 0 {
			if err := w.fillTo(v.at(r.first) + v.cluster); err != nil {
				return nil, err
			}
			for _, l := range old.lists {
				if err := w.copy(start+l.at, l.size); err != nil {
					return nil, err
				}
			}
		}
		// The files stay where they are
		own := run{file.runs[0].first + uint32(p.first), uint32(p.last - p.first + 1)}
		if n > 0 && parts[n-1].last == p.first {
			r, err := w.startFile(v.cluster)
			if err != nil {
				return nil, err
			}
			if err := w.copy(v.at(own.first), v.cluster); err != nil {
				return nil, err
			}
			part.runs = append(part.runs, r)
			own.first, own.count = own.first+1, own.count-1
		}
		if own.count > 0 {
			part.runs = append(part.runs, own)
		}
		if r, err = w.startFile(int64(len(behind))); err != nil {
			return nil, err
		}
		part.runs = append(part.runs, r)
		if err := w.write(behind); err != nil {
			return nil, err
		}
		part.size = front + middle + int64(len(behind))
		nodes = append(nodes, part)
	}
	return nodes, nil
}

type offsetReader struct {
	w  *writer
	at int64
}

func (r offsetReader) ReadAt(p []byte, at int64) (int, error) {
	return len(p), r.w.readBack(p, r.at+at)
}
