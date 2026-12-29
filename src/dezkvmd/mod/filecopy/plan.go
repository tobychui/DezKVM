package filecopy

/*
	filecopy - copies files and folders from one drive to another

	MakePlan looks at what has to be copied and finds what is in the way: names
	that exist already, too little space, files that the file system of the
	target cannot hold. Run copies. Every file is written under a temporary
	name, read back from the drive, compared and only then renamed, so a file
	with its real name is always complete.

	All paths stay inside the two folders, also if a drive has symbolic links
	that lead somewhere else (see os.Root).
*/

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Existing says what to do with a file whose name exists on the target.
type Existing string

const (
	Undecided Existing = ""
	Replace   Existing = "replace"
	KeepBoth  Existing = "keep" // the new one gets another name
	Skip      Existing = "skip"
)

// Request says what to copy. Paths use slashes and start at the root folder of
// the drive.
type Request struct {
	From     *os.Root
	Paths    []string
	To       *os.Root
	Folder   string // has to exist
	Existing Existing
	Move     bool // delete the originals
}

// Omitted is a file that cannot be copied.
type Omitted struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

const listAtMost = 50

// Plan is what a copy would do.
type Plan struct {
	Files     int       `json:"files"`
	Folders   int       `json:"folders"`
	Bytes     int64     `json:"bytes"`
	Free      int64     `json:"free"`              // space on the target
	Need      int64     `json:"need"`              // the most space that is used on the way
	Skipped   int       `json:"skipped"`           // exist already
	Existing  []string  `json:"existing"`          // the first names that exist already
	Exist     int       `json:"existing_count"`    // how many do
	Omitted   []Omitted `json:"omitted"`           // the first files that cannot be copied
	Omissions int       `json:"omitted_count"`     // how many cannot
	Name      string    `json:"name"`              // of the first file or folder
	Blocked   string    `json:"blocked,omitempty"` // why nothing can be copied

	request Request
	items   []item
}

type item struct {
	from, to string
	folder   bool
	size     int64
	mode     fs.FileMode
	info     fs.FileInfo
}

// volume is what the file system of the target can do.
type volume struct {
	free    int64
	block   int64
	maxFile int64 // 0 without a limit
	windows bool  // forbids some characters, a and A are the same name
}

const tooLarge = "it is larger than 4 GB, which this file system (FAT32) cannot hold"

var volumeOf = systemVolume // replaced in tests

// Clean turns a path from the page into one for os.Root. It never leaves the
// root folder, whatever is in it.
func Clean(name string) string {
	if name = path.Clean("/" + strings.ReplaceAll(name, `\`, "/"))[1:]; name == "" {
		return "."
	}
	return name
}

type planner struct {
	*Plan
	ctx    context.Context
	volume volume
	same   bool            // both are the same drive
	taken  map[string]bool // names that this copy creates
	fresh  map[string]bool // folders that this copy creates, nothing is in them
	used   int64
}

// MakePlan looks at the files. It changes nothing.
func MakePlan(ctx context.Context, r Request) (*Plan, error) {
	r.Folder = Clean(r.Folder)
	target, err := r.To.Stat(r.Folder)
	if err != nil || !target.IsDir() {
		return nil, errors.New("the target folder does not exist")
	}
	p := &planner{
		Plan: &Plan{request: r, Existing: []string{}, Omitted: []Omitted{}}, ctx: ctx,
		taken: map[string]bool{}, fresh: map[string]bool{},
	}
	if p.volume, err = volumeOf(r.To.Name()); err != nil {
		return nil, fmt.Errorf("the target drive does not answer: %w", err)
	}
	a, errA := r.From.Stat(".")
	b, errB := r.To.Stat(".")
	p.same = errA == nil && errB == nil && os.SameFile(a, b)
	p.Free = p.volume.free

	for _, name := range r.Paths {
		from := Clean(name)
		if from == "." {
			return nil, errors.New("choose files or folders, not the whole drive")
		}
		info, err := r.From.Lstat(from)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", from, reason(err))
		}
		to := path.Join(r.Folder, path.Base(from))
		if p.same && info.IsDir() && (r.Folder == from || strings.HasPrefix(r.Folder, from+"/")) {
			return nil, fmt.Errorf("%s cannot be copied into itself", from)
		}
		if p.same && to == from {
			if r.Move {
				return nil, fmt.Errorf("%s is in this folder already", from)
			}
			to = p.otherName(to) // a second one beside it
		}
		if p.Name == "" {
			p.Name = path.Base(from)
		}
		if err := p.add(from, to, info); err != nil {
			return nil, err
		}
	}
	if p.Need > p.Free {
		p.Blocked = fmt.Sprintf("there is not enough space: %s are needed, %s are free", inMB(p.Need), inMB(p.Free))
	}
	return p.Plan, nil
}

func (p *planner) omit(name, why string) {
	p.Omissions++
	if len(p.Omitted) < listAtMost {
		p.Omitted = append(p.Omitted, Omitted{name, why})
	}
}

func (p *planner) exists(name string) {
	p.Exist++
	if len(p.Existing) < listAtMost {
		p.Existing = append(p.Existing, name)
	}
}

func (p *planner) key(name string) string {
	if p.volume.windows {
		return strings.ToLower(name)
	}
	return name
}

// onTarget returns what has the name on the target already, nil if nothing.
func (p *planner) onTarget(name string) fs.FileInfo {
	if p.fresh[path.Dir(name)] {
		return nil
	}
	info, err := p.request.To.Lstat(name)
	if err != nil {
		return nil
	}
	return info
}

// otherName finds a free name: "a.txt" becomes "a (2).txt".
func (p *planner) otherName(name string) string {
	return otherName(name, func(next string) bool { return p.taken[p.key(next)] || p.onTarget(next) != nil })
}

func otherName(name string, taken func(string) bool) string {
	folder, base := path.Split(name)
	ending := path.Ext(base)
	if ending == base { // .profile
		ending = ""
	}
	stem := strings.TrimSuffix(base, ending)
	for n := 2; ; n++ {
		if next := fmt.Sprintf("%s%s (%d)%s", folder, stem, n, ending); !taken(next) {
			return next
		}
	}
}

func (p *planner) add(from, to string, info fs.FileInfo) error {
	if err := p.ctx.Err(); err != nil {
		return context.Cause(p.ctx)
	}
	kind := info.Mode().Type()
	if kind != 0 && kind != fs.ModeDir {
		p.omit(from, "links and special files are not copied")
		return nil
	}
	if why := p.volume.badName(path.Base(to)); why != "" {
		p.omit(from, why)
		return nil
	}
	old := p.onTarget(to)
	if p.taken[p.key(to)] { // a.txt and A.txt on a drive that takes them for the same
		to, old = p.otherName(to), nil
	}
	if info.IsDir() {
		return p.addFolder(from, to, info, old)
	}

	size := info.Size()
	if p.volume.maxFile > 0 && size > p.volume.maxFile {
		p.omit(from, tooLarge)
		return nil
	}
	freed := int64(0)
	if old != nil {
		p.exists(from)
		switch {
		case p.request.Existing == Skip:
			p.Skipped++
			return nil
		case p.request.Existing == KeepBoth:
			to = p.otherName(to)
		case !old.Mode().IsRegular():
			p.omit(from, "there is a folder with this name")
			return nil
		default:
			freed = p.onDisk(old.Size())
		}
	}
	p.taken[p.key(to)] = true
	p.items = append(p.items, item{from: from, to: to, size: size, mode: info.Mode().Perm(), info: info})
	p.Files++
	p.Bytes += size
	p.used += p.onDisk(size) // the old one is deleted after the new one is complete
	p.Need = max(p.Need, p.used)
	p.used -= freed
	return nil
}

func (p *planner) onDisk(size int64) int64 {
	return (size + p.volume.block - 1) / p.volume.block * p.volume.block
}

// addFolder adds a folder with everything in it. One that exists already is
// filled up.
func (p *planner) addFolder(from, to string, info, old fs.FileInfo) error {
	if old != nil && !old.IsDir() {
		p.exists(from)
		if p.request.Existing != KeepBoth {
			p.omit(from, "there is a file with this name")
			return nil
		}
		to, old = p.otherName(to), nil
	}
	if old == nil {
		p.fresh[to] = true
		p.used += p.volume.block
		p.Need = max(p.Need, p.used)
	}
	p.taken[p.key(to)] = true
	p.items = append(p.items, item{from: from, to: to, folder: true, mode: info.Mode().Perm(), info: info})
	p.Folders++

	entries, err := readFolder(p.request.From, from)
	if err != nil {
		p.omit(from, reason(err).Error())
		return nil
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			p.omit(path.Join(from, e.Name()), reason(err).Error())
			continue
		}
		if err := p.add(path.Join(from, e.Name()), path.Join(to, e.Name()), info); err != nil {
			return err
		}
	}
	return nil
}

func readFolder(root *os.Root, name string) ([]fs.DirEntry, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// badName tells why the file system cannot take the name, "" if it can.
func (v volume) badName(name string) string {
	if !v.windows {
		return ""
	}
	if i := strings.IndexFunc(name, func(r rune) bool { return r < 32 || strings.ContainsRune(`<>:"\|?*`, r) }); i >= 0 {
		r, _ := utf8.DecodeRuneInString(name[i:])
		return fmt.Sprintf("this file system does not allow %q in a name", r)
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "this file system does not allow a name that ends with a dot or a space"
	}
	return ""
}

// Problem tells what has to be decided or solved before the plan can run, nil
// if nothing. omit allows to leave out files that cannot be copied.
func (p *Plan) Problem(omit bool) error {
	switch {
	case p.Blocked != "":
		return errors.New(p.Blocked)
	case p.Exist > 0 && p.request.Existing == Undecided:
		return fmt.Errorf("%s exists already, choose what to do with existing files: replace, keep or skip", some(p.Existing[0], p.Exist))
	case p.Omissions > 0 && !omit:
		return fmt.Errorf("%s cannot be copied: %s", some(p.Omitted[0].Name, p.Omissions), p.Omitted[0].Reason)
	}
	return nil
}

func inMB(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }

func some(name string, count int) string {
	if count > 1 {
		return fmt.Sprintf("%s and %d more", name, count-1)
	}
	return name
}

/* ---- For uploads, which follow the same rules ---- */

// CheckFile tells why a drive cannot hold a file, nil if it can, and how much
// space is free.
func CheckFile(drive *os.Root, name string, size int64) (free int64, err error) {
	v, err := volumeOf(drive.Name())
	if err != nil {
		return 0, fmt.Errorf("the drive does not answer: %w", err)
	}
	if why := v.badName(path.Base(name)); why != "" {
		return 0, errors.New(why)
	}
	if v.maxFile > 0 && size > v.maxFile {
		return 0, errors.New(tooLarge)
	}
	return v.free, nil
}

// OtherName finds a name that does not exist yet: "a.txt" becomes "a (2).txt".
func OtherName(drive *os.Root, name string) string {
	return otherName(name, func(next string) bool {
		_, err := drive.Lstat(next)
		return err == nil
	})
}

// Flush returns when everything is on the drive.
func Flush(drive *os.Root) error { return flushAll(drive) }

// Reason drops the path and the system call from an error.
func Reason(err error) error { return reason(err) }

// reason drops the path and the system call from an error.
func reason(err error) error {
	if number := syscall.Errno(0); errors.As(err, &number) {
		err = number
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("it does not exist any more")
	case isFull(err):
		return errors.New("the drive is full")
	}
	return err
}
