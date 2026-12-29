// Package winusb makes a USB drive that starts Windows Setup out of the image
// of a Windows disc.
//
// Most images for Linux can be written to a drive as they are, because they
// hold a partition table as well. Those of Windows do not: they only work on a
// DVD. For a drive, the files have to be on a FAT32 partition, where a
// computer with UEFI finds what it starts. This is also what the tool of
// Microsoft does.
//
//	udf.go    finds the files in the image
//	fat32.go  the partition and its folders
//	wim.go    splits install.wim, which is too large for FAT32
//
// The image is read once from the beginning to the end, so it can come from a
// browser without being stored. Everything is written straight to the disk,
// without mounting anything, and is read back at the end.
package winusb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"unsafe"
)

// Kind tells how an image gets onto a USB drive.
type Kind string

const (
	// Raw images are written as they are.
	Raw Kind = "raw"
	// Windows images need this package.
	Windows Kind = "windows"
	// OldWindows images only start computers without UEFI, like Windows 7.
	OldWindows Kind = "old-windows"
)

const (
	// diskAlign is for disks that are used without the memory of the kernel
	diskAlign = 4096
	blockSize = 4 << 20
	// maxFront is how much of an image is kept to find its files
	maxFront = 64 << 20
)

var (
	// ErrOldWindows is returned for images that cannot start with UEFI.
	ErrOldWindows = errors.New("this version of Windows has no files to start in UEFI mode, so it does not work from a USB drive that is made here")

	errTooSmall   = errors.New("the files of the image do not fit on the USB drive")
	errIncomplete = errors.New("the image is not complete")
	errOrder      = errors.New("the files in this image have an unusual order, it cannot be written")
	errFar        = errors.New("the list of files is not at the beginning of this image, add it to the library first and write it from there")
)

// Device is a whole disk. Every access has an aligned place, length and
// buffer.
type Device interface {
	io.ReaderAt
	io.WriterAt
	Sync() error
}

// Progress hears how far it is.
type Progress interface {
	Step(step, item string)
	Wrote(n int64)
	Checked(n int64)
}

// AlignedBuffer returns memory that a disk can use directly.
func AlignedBuffer(size int) []byte {
	raw := make([]byte, size+diskAlign)
	skip := -int(uintptr(unsafe.Pointer(&raw[0]))) & (diskAlign - 1)
	return raw[skip:][:size:size]
}

/* ---- What kind of image it is ---- */

// Look finds out how an image has to be written.
func Look(r io.ReaderAt) Kind {
	kind, _, err := look(r)
	if err != nil {
		return Raw
	}
	return kind
}

func look(r io.ReaderAt) (Kind, *udf, error) {
	first := make([]byte, 512)
	if _, err := r.ReadAt(first, 0); err != nil || hasPartitions(first) {
		return Raw, nil, nil
	}
	u, err := readUDF(r)
	if errors.Is(err, errNoUDF) || errors.Is(err, errUnsupported) {
		return Raw, nil, nil
	}
	if err != nil {
		return Raw, nil, err
	}
	setup, uefi := false, false
	for _, e := range u.entries {
		name := strings.ToLower(e.path)
		setup = setup || name == "sources/boot.wim"
		start, _ := path.Match("efi/boot/boot*.efi", name)
		uefi = uefi || start
	}
	switch {
	case !setup:
		return Raw, nil, nil
	case !uefi:
		return OldWindows, u, nil
	}
	return Windows, u, nil
}

// hasPartitions tells whether an image is made for USB drives already.
func hasPartitions(sector []byte) bool {
	if sector[510] != 0x55 || sector[511] != 0xAA {
		return false
	}
	for i := range 4 {
		if sector[446+16*i+4] != 0 {
			return true
		}
	}
	return false
}

// Image is one of Windows.
type Image struct {
	*udf
	src io.Reader
}

// Open looks at the beginning of an image. Without an error there is either an
// Image or, if it has to be written as it is, a reader with all of its data.
// A file can also have its list of files further behind.
func Open(src io.Reader) (*Image, io.Reader, error) {
	places, stored := src.(io.ReaderAt)
	if !stored {
		f := &front{src: src}
		places, src = f, f
	}
	kind, u, err := look(places)
	switch {
	case err != nil:
		return nil, nil, err
	case kind == OldWindows:
		return nil, nil, ErrOldWindows
	case kind == Windows:
		return &Image{u, src}, nil, nil
	}
	return nil, src, nil
}

// front keeps the beginning of a stream, to read it more than once.
type front struct {
	src  io.Reader
	have []byte
	read int // by Read
	err  error
}

func (f *front) ReadAt(p []byte, at int64) (int, error) {
	end := at + int64(len(p))
	if end > maxFront {
		return 0, errFar
	}
	if missing := end - int64(len(f.have)); missing > 0 && f.err == nil {
		had := len(f.have)
		f.have = append(f.have, make([]byte, roundUp(missing, 1<<20))...)
		n, err := io.ReadFull(f.src, f.have[had:])
		f.have = f.have[:had+n]
		if err == io.ErrUnexpectedEOF {
			err = io.EOF
		}
		f.err = err
	}
	if at >= int64(len(f.have)) {
		return 0, f.err
	}
	n := copy(p, f.have[at:])
	if n < len(p) {
		return n, f.err
	}
	return n, nil
}

func (f *front) Read(p []byte) (int, error) {
	if f.read < len(f.have) {
		n := copy(p, f.have[f.read:])
		if f.read += n; f.read == len(f.have) {
			f.have, f.read = nil, 0
		}
		return n, nil
	}
	if f.err != nil {
		return 0, f.err
	}
	return f.src.Read(p)
}

/* ---- Writing ---- */

// source is the image while it is read once.
type source struct {
	r        io.Reader
	at       int64
	progress Progress
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.at += int64(n)
	s.progress.Wrote(int64(n))
	return n, err
}

func (s *source) skipTo(at int64) error {
	if at < s.at {
		return errOrder
	}
	return complete(io.CopyN(io.Discard, s, at-s.at))
}

func complete(_ int64, err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return errIncomplete
	}
	return err
}

// Write erases a disk of this size and puts the files on it.
func (i *Image) Write(ctx context.Context, dev Device, size int64, progress Progress) error {
	v, err := newVolume(size, i.label)
	if err != nil {
		return err
	}
	root, files, err := i.tree(v)
	if err != nil {
		return err
	}
	w := &writer{ctx: ctx, dev: dev, volume: v, buf: AlignedBuffer(blockSize), spare: AlignedBuffer(blockSize)}

	// What is on the drive now must not be used any more, also if this does
	// not get to the end
	progress.Step("writing", "")
	if err := w.write(make([]byte, partitionStart)); err != nil {
		return err
	}
	if err := w.moveTo(v.data); err != nil {
		return err
	}
	w.written = nil

	src := &source{r: i.src, progress: progress}
	if err := w.copyFiles(src, files); err != nil {
		return err
	}
	progress.Step("arranging", "")
	if err := w.finishFiles(files); err != nil {
		return err
	}
	if err := w.writeTables(root); err != nil {
		return err
	}
	progress.Step("flushing", "")
	if err := dev.Sync(); err != nil {
		return fmt.Errorf("the USB drive did not write everything: %w", err)
	}
	progress.Step("checking", "")
	return w.check(src.at, progress)
}

// planned is a file of the image and what becomes of it.
type planned struct {
	entry
	node   *node
	folder *node
	twin   *planned // has the same content, which is in the image only once
}

func (p *planned) tooLarge() bool { return p.size > maxFile }

// tree makes the folders, and lists the files in the order of their content.
func (i *Image) tree(v *volume) (*node, []*planned, error) {
	root := &node{folder: true}
	known := map[string]*node{"": root}
	files, need := []*planned{}, uint64(0)
	for _, e := range i.entries {
		folder, name := path.Split(e.path)
		above, key := known[strings.ToLower(strings.TrimSuffix(folder, "/"))], strings.ToLower(e.path)
		if known[key] != nil {
			return nil, nil, fmt.Errorf("the image has two files with the name %s", e.path)
		}
		n := &node{name: name, folder: e.folder, time: e.time, size: e.size}
		known[key] = n
		above.children = append(above.children, n)
		if root.time.Before(e.time) {
			root.time = e.time
		}
		if !e.folder {
			p := &planned{entry: e, node: n, folder: above}
			if p.tooLarge() && !strings.EqualFold(path.Ext(name), ".wim") {
				return nil, nil, fmt.Errorf("%s is larger than 4 GB, which is not possible on a drive that starts Windows", e.path)
			}
			files = append(files, p)
			need += uint64((e.size + v.cluster - 1) / v.cluster)
		}
	}
	if need > uint64(v.clusters) {
		return nil, nil, errTooSmall
	}
	begin := func(p *planned) int64 {
		if len(p.extents) == 0 {
			return -1
		}
		return p.extents[0].at
	}
	slices.SortStableFunc(files, func(a, b *planned) int { return int(min(1, max(-1, begin(a)-begin(b)))) })
	for k, p := range files[:max(0, len(files)-1)] {
		next := files[k+1]
		if len(p.extents) > 0 && begin(p) == begin(next) && p.size == next.size {
			next.twin = p
			if p.twin != nil {
				next.twin = p.twin
			}
		}
	}
	return root, files, nil
}

// writer writes to the disk and remembers what has to be there.
type writer struct {
	ctx    context.Context
	dev    Device
	volume *volume

	buf     []byte
	n       int   // bytes in buf
	at      int64 // where buf begins on the disk
	spare   []byte
	written []block
}

type block struct {
	at, size int64
	sum      [sha256.Size]byte
}

func (w *writer) flush() error {
	if w.ctx.Err() != nil {
		return context.Cause(w.ctx)
	}
	if w.n == 0 {
		return nil
	}
	size := int(roundUp(int64(w.n), diskAlign))
	clear(w.buf[w.n:size])
	if _, err := w.dev.WriteAt(w.buf[:size], w.at); err != nil {
		return fmt.Errorf("writing to the USB drive failed at %d: %w", w.at, err)
	}
	w.written = append(w.written, block{w.at, int64(size), sha256.Sum256(w.buf[:size])})
	w.at += int64(size)
	w.n = 0
	return nil
}

func (w *writer) moveTo(at int64) error {
	err := w.flush()
	w.at = at
	return err
}

func (w *writer) write(p []byte) error {
	for len(p) > 0 {
		n := copy(w.buf[w.n:], p)
		w.n += n
		p = p[n:]
		if w.n == len(w.buf) {
			if err := w.flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *writer) writeFrom(r io.Reader, size int64) error {
	for size > 0 {
		n, err := io.ReadFull(r, w.buf[w.n:][:min(size, int64(len(w.buf)-w.n))])
		w.n += n
		size -= int64(n)
		if err != nil {
			return complete(0, err)
		}
		if w.n == len(w.buf) {
			if err := w.flush(); err != nil {
				return err
			}
		}
	}
	return nil
}

// fillTo writes zeros up to a place a little further on.
func (w *writer) fillTo(at int64) error {
	missing := at - w.at - int64(w.n)
	if missing < 0 || missing > blockSize {
		return errors.New("internal error: wrong place on the drive")
	}
	return w.write(make([]byte, missing))
}

// settle writes everything, up to the end of the cluster.
func (w *writer) settle() error {
	v := w.volume
	if err := w.fillTo(v.data + roundUp(w.at+int64(w.n)-v.data, v.cluster)); err != nil {
		return err
	}
	return w.flush()
}

// startFile reserves clusters. Whatever is written next goes there.
func (w *writer) startFile(size int64) (run, error) {
	r, err := w.volume.take(size)
	if err != nil {
		return r, err
	}
	return r, w.fillTo(w.volume.at(r.first))
}

// readBack reads what was written before the last settle.
func (w *writer) readBack(p []byte, at int64) error {
	for len(p) > 0 {
		if w.ctx.Err() != nil {
			return context.Cause(w.ctx)
		}
		skip := at % diskAlign
		size := min(roundUp(skip+int64(len(p)), diskAlign), int64(len(w.spare)))
		if n, err := w.dev.ReadAt(w.spare[:size], at-skip); int64(n) < size {
			return fmt.Errorf("reading from the USB drive failed at %d: %w", at, err)
		}
		n := copy(p, w.spare[skip:size])
		p, at = p[n:], at+int64(n)
	}
	return nil
}

// copy adds something that is on the drive already.
func (w *writer) copy(at, size int64) error {
	b := make([]byte, min(size, 1<<20))
	for ; size > 0; size -= int64(len(b)) {
		b = b[:min(size, int64(len(b)))]
		if err := w.readBack(b, at); err != nil {
			return err
		}
		if err := w.write(b); err != nil {
			return err
		}
		at += int64(len(b))
	}
	return nil
}

// copyFiles reads the image and writes all files that are in it.
func (w *writer) copyFiles(src *source, files []*planned) error {
	for _, p := range files {
		if len(p.extents) == 0 || p.twin != nil {
			continue
		}
		r, err := w.startFile(p.size)
		if err != nil {
			return err
		}
		p.node.runs = []run{r}
		for _, x := range p.extents {
			if err := src.skipTo(x.at); err != nil {
				return err
			}
			if err := w.writeFrom(src, x.size); err != nil {
				return err
			}
		}
	}
	// Whoever sends the image waits until all of it was read
	_, err := io.Copy(io.Discard, src)
	return err
}

// finishFiles writes the files that need something that is on the drive now.
func (w *writer) finishFiles(files []*planned) error {
	if err := w.settle(); err != nil {
		return err
	}
	for _, p := range files {
		if p.twin == nil && len(p.inside) == 0 {
			continue
		}
		r, err := w.startFile(p.size)
		if err != nil {
			return err
		}
		p.node.runs = []run{r}
		if p.twin != nil {
			err = w.copy(w.volume.at(p.twin.node.runs[0].first), p.size)
		} else {
			err = w.write(p.inside)
		}
		if err != nil {
			return err
		}
	}
	for _, p := range files {
		if !p.tooLarge() {
			continue
		}
		if err := w.settle(); err != nil {
			return err
		}
		parts, err := w.splitWIM(p.node, strings.TrimSuffix(p.node.name, path.Ext(p.node.name)))
		if err != nil {
			return err
		}
		at := slices.Index(p.folder.children, p.node)
		p.folder.children = slices.Replace(p.folder.children, at, at+1, parts...)
	}
	return nil
}

// writeTables writes the folders and everything in front of the files.
func (w *writer) writeTables(root *node) error {
	v := w.volume
	if err := v.placeFolders(root); err != nil {
		return err
	}
	var folders func(n *node, above uint32) error
	folders = func(n *node, above uint32) error {
		data, err := v.folderData(n, above, n == root)
		if err != nil {
			return err
		}
		if err := w.fillTo(v.at(n.runs[0].first)); err != nil {
			return err
		}
		if err := w.write(data); err != nil {
			return err
		}
		self := n.runs[0].first
		if n == root {
			self = 0
		}
		for _, c := range n.children {
			if c.folder {
				if err := folders(c, self); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := folders(root, 0); err != nil {
		return err
	}
	if err := w.moveTo(partitionStart); err != nil {
		return err
	}
	table := v.tables(root)
	for _, b := range [][]byte{v.reservedPart(root), table, table} {
		if err := w.write(b); err != nil {
			return err
		}
	}
	// The computer finds the partition only when everything else is there
	if err := w.moveTo(0); err != nil {
		return err
	}
	if err := w.write(v.partitionTable()); err != nil {
		return err
	}
	return w.flush()
}

// check reads everything back. total is what the progress should add up to.
func (w *writer) check(total int64, progress Progress) error {
	all, did, told := int64(0), int64(0), int64(0)
	for _, b := range w.written {
		all += b.size
	}
	for _, b := range w.written {
		if w.ctx.Err() != nil {
			return context.Cause(w.ctx)
		}
		data := w.spare[:b.size]
		if n, err := w.dev.ReadAt(data, b.at); int64(n) < b.size {
			return fmt.Errorf("reading from the USB drive failed at %d: %w", b.at, err)
		}
		if got := sha256.Sum256(data); !bytes.Equal(got[:], b.sum[:]) {
			return fmt.Errorf("verification failed: the USB drive does not hold what was written to it at %d", b.at)
		}
		did += b.size
		now := int64(float64(did) / float64(all) * float64(total))
		progress.Checked(now - told)
		told = now
	}
	return nil
}
