package filecopy

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"unsafe"
)

const (
	bufferSize = 1 << 20
	sector     = 4096 // what direct access needs its buffers aligned to

	// Small files are written to the drive together, that is much faster
	groupBytes = 32 << 20
	groupFiles = 100

	tempPrefix = ".dezkvm-"
	tempSuffix = ".part"
)

// Progress hears about the copy.
type Progress interface {
	Step(step, name string)
	Wrote(n int64)
	Checked(n int64)
	Result(name string)
	Problem(name, reason string)
	// Pace is called before n bytes are read from or written to a drive. It
	// may wait.
	Pace(ctx context.Context, target bool, n int64) error
}

// The steps that Progress hears about
const (
	Writing  = "writing"
	Flushing = "flushing"
	Checking = "checking"
)

type copier struct {
	*Plan
	ctx      context.Context
	from, to *os.Root
	progress Progress
	buffer   []byte
	temps    int
	seen     map[string]bool // folders that were cleaned of leftovers
	folders  []string        // originals
}

// written is a file that has its temporary name.
type written struct {
	item
	temp string
	sum  [sha256.Size]byte
	size int64
}

// Run copies what is in the plan. A file that cannot be read is reported and
// left out, anything that is wrong with the target ends the copy.
func (p *Plan) Run(ctx context.Context, progress Progress) error {
	c := &copier{
		Plan: p, ctx: ctx, from: p.request.From, to: p.request.To, progress: progress,
		buffer: aligned(bufferSize), seen: map[string]bool{},
	}
	var group []item
	bytes := int64(0)
	for _, it := range p.items {
		if it.folder {
			if err := c.flush(&group, &bytes); err != nil {
				return err
			}
			if err := c.makeFolder(it); err != nil {
				return err
			}
			continue
		}
		group = append(group, it)
		if bytes += it.size; bytes >= groupBytes || len(group) >= groupFiles {
			if err := c.flush(&group, &bytes); err != nil {
				return err
			}
		}
	}
	if err := c.flush(&group, &bytes); err != nil {
		return err
	}
	if p.request.Move {
		c.removeFolders()
	}
	progress.Step(Flushing, "")
	return flushAll(c.to, c.from)
}

func (c *copier) flush(group *[]item, bytes *int64) error {
	err := c.copyGroup(*group)
	*group, *bytes = nil, 0
	return err
}

func (c *copier) makeFolder(it item) error {
	if err := c.to.Mkdir(it.to, it.mode|0700); err != nil {
		if info, statErr := c.to.Stat(it.to); statErr != nil || !info.IsDir() {
			return fmt.Errorf("the folder %s cannot be created: %w", it.to, reason(err))
		}
	}
	c.folders = append(c.folders, it.from)
	return nil
}

func (c *copier) copyGroup(group []item) error {
	if len(group) == 0 {
		return context.Cause(c.ctx)
	}
	var files []written
	defer func() {
		for _, f := range files { // what did not get its real name
			_ = c.to.Remove(f.temp)
		}
	}()
	for _, it := range group {
		c.cleanUp(path.Dir(it.to))
		c.progress.Step(Writing, it.from)
		f, readErr, err := c.write(it)
		if f != nil {
			files = append(files, *f)
		}
		if err != nil {
			return err
		}
		if readErr != nil {
			c.progress.Problem(it.from, reason(readErr).Error())
			_ = c.to.Remove(f.temp)
			files = files[:len(files)-1]
		}
	}
	c.progress.Step(Flushing, "")
	if err := flushAll(c.to); err != nil {
		return fmt.Errorf("the last data cannot be written: %w", reason(err))
	}
	for _, f := range files {
		c.progress.Step(Checking, f.from)
		if err := c.check(f); err != nil {
			return err
		}
	}
	complete := files
	for len(files) > 0 {
		f := files[0]
		if err := c.to.Rename(f.temp, f.to); err != nil {
			return fmt.Errorf("%s cannot be created: %w", f.to, reason(err))
		}
		files = files[1:]
		c.progress.Result(f.to)
	}
	if !c.request.Move {
		return nil
	}
	// The new names have to be on the drive before the originals go
	if err := flushAll(c.to); err != nil {
		return fmt.Errorf("the last data cannot be written: %w", reason(err))
	}
	for _, f := range complete {
		if err := c.from.Remove(f.from); err != nil {
			c.progress.Problem(f.from, "it was copied, but the original cannot be deleted: "+reason(err).Error())
		}
	}
	return nil
}

// removeFolders deletes the folders that are empty after a move.
func (c *copier) removeFolders() {
	for _, name := range slices.Backward(c.folders) {
		_ = c.from.Remove(name) // fails if something was left out
	}
}

// cleanUp deletes what a copy left behind that was cut off, for example by a
// power failure.
func (c *copier) cleanUp(folder string) {
	if c.seen[folder] {
		return
	}
	c.seen[folder] = true
	entries, err := readFolder(c.to, folder)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(e.Name(), tempPrefix) && strings.HasSuffix(e.Name(), tempSuffix) {
			_ = c.to.Remove(path.Join(folder, e.Name()))
		}
	}
}

// write copies a file to its temporary name. readErr is about the original,
// err about the target.
func (c *copier) write(it item) (f *written, readErr, err error) {
	c.temps++
	f = &written{item: it, temp: path.Join(path.Dir(it.to), fmt.Sprintf("%s%d%s", tempPrefix, c.temps, tempSuffix))}
	in, readErr := c.from.Open(it.from)
	if readErr != nil {
		return f, readErr, nil
	}
	defer in.Close()
	if info, statErr := in.Stat(); statErr != nil || !info.Mode().IsRegular() {
		return f, errors.New("it is not a file any more"), nil
	}
	out, err := c.to.OpenFile(f.temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, it.mode|0600)
	if err != nil {
		return nil, nil, fmt.Errorf("%s cannot be written: %w", it.to, reason(err))
	}
	defer out.Close()

	steady := newSteady(out)
	hash := sha256.New()
	for readErr == nil {
		var n int
		n, readErr = io.ReadFull(in, c.buffer)
		if err := c.pace(false, n); err != nil {
			return f, nil, err
		}
		if err := c.pace(true, n); err != nil {
			return f, nil, err
		}
		hash.Write(c.buffer[:n])
		if _, err := out.Write(c.buffer[:n]); err != nil {
			return f, nil, fmt.Errorf("%s cannot be written: %w", it.to, reason(err))
		}
		if err := steady.wrote(int64(n)); err != nil {
			return f, nil, fmt.Errorf("%s cannot be written: %w", it.to, reason(err))
		}
		f.size += int64(n)
		c.progress.Wrote(int64(n))
	}
	if readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return f, readErr, nil
	}
	if err := out.Close(); err != nil {
		return f, nil, fmt.Errorf("%s cannot be written: %w", it.to, reason(err))
	}
	_ = c.to.Chtimes(f.temp, it.info.ModTime(), it.info.ModTime())
	hash.Sum(f.sum[:0])
	return f, nil, nil
}

func (c *copier) pace(target bool, n int) error {
	if c.ctx.Err() != nil {
		return context.Cause(c.ctx)
	}
	return c.progress.Pace(c.ctx, target, int64(n))
}

// check reads the file back from the drive and compares it.
func (c *copier) check(f written) error {
	in, err := openUncached(c.to, f.temp)
	if err != nil {
		return fmt.Errorf("%s cannot be read back: %w", f.to, reason(err))
	}
	defer in.Close()
	hash := sha256.New()
	size := int64(0)
	for size < f.size { // direct access does not allow to read on at the end
		n, err := in.Read(c.buffer)
		if err == io.EOF {
			break // it is too short, so the sum is wrong
		}
		if err != nil {
			return fmt.Errorf("%s cannot be read back: %w", f.to, reason(err))
		}
		hash.Write(c.buffer[:n])
		size += int64(n)
		c.progress.Checked(int64(n))
		if err := c.pace(true, n); err != nil {
			return err
		}
	}
	if [sha256.Size]byte(hash.Sum(nil)) != f.sum {
		return fmt.Errorf("%s was not written correctly, the drive may be damaged", f.to)
	}
	return nil
}

// aligned returns a buffer for direct access.
func aligned(size int) []byte {
	raw := make([]byte, size+sector)
	skip := (sector - int(uintptr(unsafe.Pointer(&raw[0]))%sector)) % sector
	return raw[skip : skip+size]
}
