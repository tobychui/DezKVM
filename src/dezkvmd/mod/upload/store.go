package upload

/*
	store.go - uploads that wait in a folder until they are complete

	Every upload has a folder of its own:

	  info.json  name, size and who sends it
	  data       the file, as far as it is here
	  hashes     SHA-256 of every chunk that is safe on the disk

	hashes tells how much is here. It is written after the chunks are on the
	disk, so an upload goes on after a restart or power failure as well. At the
	end the whole file is read back from the disk and compared with the hashes.

	The folder can be on a USB drive that comes from somewhere else, so nothing
	in it is trusted. os.Root keeps links from leading away from the drive.
*/

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// comeBack is how long a page that lost its connection is expected again.
var comeBack = time.Minute

const (
	// keepUnfinished is how long an upload waits for the rest
	keepUnfinished = 7 * 24 * time.Hour
	// keepFinished is how many finished uploads are remembered, for pages
	// that lost their connection at the last moment
	keepFinished = 100
	// maxDamaged is how often damaged chunks are sent again
	maxDamaged = 3
	// maxSize bounds the hashes, which are kept in memory
	maxSize = 1 << 40
	maxInfo = 64 << 10
)

// leaveTime is how long a drive that was pulled out answers with errors before
// the host knows that it is gone.
var leaveTime = 3 * time.Second

// ErrUnknown is returned for an upload that is not here.
var ErrUnknown = errors.New("the upload was not found")

var uploadID = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// Info is what is known about a stored upload.
type Info struct {
	Name    string    `json:"name"`
	Folder  string    `json:"folder,omitempty"` // where the file goes
	Size    int64     `json:"size"`
	Replace bool      `json:"replace"`
	User    string    `json:"user,omitempty"`
	Started time.Time `json:"started"`
}

// Unfinished describes an upload that is not complete.
type Unfinished struct {
	ID string `json:"id"`
	Info
	Have   int64     `json:"have"`   // bytes that are safe on the disk
	Active bool      `json:"active"` // a page is sending
	Until  time.Time `json:"until"`  // when it is deleted
}

// StoreOptions say where the files go.
type StoreOptions struct {
	Folder string // of the unfinished uploads
	Disk   string // what the page calls the disk, like "the KVM host"
	// Reserve takes the space for the whole file at the start
	Reserve bool
	// Removable is for a disk that somebody can pull out
	Removable bool

	// Check looks at a new upload before it starts and may correct it.
	// missing is what the others still need, unless it is reserved.
	Check func(info *Info, missing int64) error
	// Keep gives a complete file its name, and returns that.
	Keep func(data string, info Info, sum string) (string, error)
	// Sync returns when the name is on the disk.
	Sync func() error
	// Explain can make an error of the disk easier to understand.
	Explain func(error) error
	// Changed is called when uploads come, go or stop.
	Changed func()
	// Pace is called before n bytes are written or read. It may wait.
	Pace func(ctx context.Context, n int64) error
}

// Store has the unfinished uploads of one disk.
type Store struct {
	root *os.Root
	o    StoreOptions

	mu       sync.Mutex
	uploads  map[string]*stored
	finished []finished
	closed   error

	// disk is held by the one upload that brings its data to the disk. Files
	// that are sent together would mix there, and USB drives get slower by a
	// factor of 10 to 50 when they have to write in several places at once.
	disk sync.Mutex
}

type finished struct {
	id     string
	result Result
}

// stored is the Target of one file. Whoever has the slot uses it.
type stored struct {
	Slot
	s    *Store
	id   string
	info Info

	// Guarded by s.mu
	safe int // chunks on the disk
	used time.Time
	back time.Time // until then its page may come back, see comeBack

	// Only while somebody has the slot
	ctx        context.Context
	data, sums *os.File
	hashes     []byte // also of chunks that are not on the disk yet
	checked    int    // chunks that were compared already
	whole      hash.Hash
	damaged    int
	result     *Result
}

// OpenStore finds the uploads that did not finish before. It closes the root
// at the end.
func OpenStore(root *os.Root, o StoreOptions) *Store {
	if o.Changed == nil {
		o.Changed = func() {}
	}
	if o.Explain == nil {
		o.Explain = func(err error) error { return err }
	}
	if o.Pace == nil {
		o.Pace = func(context.Context, int64) error { return nil }
	}
	s := &Store{root: root, o: o, uploads: map[string]*stored{}}
	for _, id := range s.folders() {
		if u, err := s.load(id); err == nil {
			s.uploads[id] = u
		} else {
			s.remove(id) // it was just being created
		}
	}
	s.DeleteOld()
	return s
}

func (s *Store) folders() (names []string) {
	if info, err := s.root.Lstat(s.o.Folder); err != nil || !info.IsDir() {
		return nil
	}
	f, err := s.root.Open(s.o.Folder)
	if err != nil {
		return nil
	}
	defer f.Close()
	names, _ = f.Readdirnames(-1)
	return names
}

// remove also deletes the folder of all uploads if this was the last one.
func (s *Store) remove(id string) error {
	err := s.root.RemoveAll(path.Join(s.o.Folder, id))
	_ = s.root.Remove(s.o.Folder)
	return err
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}

func (s *Store) load(id string) (*stored, error) {
	u := &stored{s: s, id: id}
	raw, err := u.openFile("info.json", os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer raw.Close()
	if err := json.NewDecoder(io.LimitReader(raw, maxInfo)).Decode(&u.info); err != nil {
		return nil, err
	}
	if !uploadID.MatchString(id) || !validName(u.info.Name) || u.info.Size < 0 || u.info.Size > maxSize {
		return nil, errors.New("this is not an upload")
	}
	sums, err := s.root.Lstat(u.path("hashes"))
	if err != nil {
		return nil, err
	}
	data, err := s.root.Lstat(u.path("data"))
	if err != nil {
		return nil, err
	}
	u.safe, u.used = chunksHere(u.info.Size, sums.Size(), data.Size()), sums.ModTime()
	return u, nil
}

// chunksHere returns how many chunks have a hash and are really there.
func chunksHere(size, hashes, data int64) int {
	whole := Chunks(size)
	if data < size {
		whole = int(data / ChunkSize)
	}
	return int(min(hashes/sha256.Size, int64(whole)))
}

func (u *stored) path(name string) string { return path.Join(u.s.o.Folder, u.id, name) }

// openFile does not open anything that is not a file, like a pipe, which
// would block.
func (u *stored) openFile(name string, flag int) (*os.File, error) {
	if info, err := u.s.root.Lstat(u.path(name)); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", name)
	}
	return u.s.root.OpenFile(u.path(name), flag, 0)
}

/* ---- All uploads ---- */

// List returns what is not complete yet, the oldest first.
func (s *Store) List() []Unfinished {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := []Unfinished{}
	for _, u := range s.uploads {
		list = append(list, Unfinished{ID: u.id, Info: u.info, Active: u.Busy(), Until: u.used.Add(keepUnfinished), Have: u.have()})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Started.Before(list[j].Started) })
	return list
}

func (u *stored) have() int64 { return min(int64(u.safe)*ChunkSize, u.info.Size) }

// Find returns an upload that is not complete yet, or the result of one that
// has just finished. Both are nil for one that is not here.
func (s *Store) Find(id string) (*Unfinished, *Result) {
	for _, u := range s.List() {
		if u.ID == id {
			return &u, nil
		}
	}
	return nil, s.result(id)
}

// Busy reports whether a page is sending something, or has just lost its
// connection.
func (s *Store) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.uploads {
		if u.Busy() || time.Now().Before(u.back) {
			return true
		}
	}
	return false
}

// DeleteOld deletes the uploads that nobody goes on with.
func (s *Store) DeleteOld() {
	for _, u := range s.List() {
		if !u.Active && time.Now().After(u.Until) {
			_ = s.Delete(u.ID)
		}
	}
}

// Delete ends an upload and deletes what has arrived.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	u := s.uploads[id]
	delete(s.uploads, id)
	s.mu.Unlock()
	if u == nil {
		return ErrUnknown
	}
	u.Stop(ErrDeleted)
	defer s.o.Changed()
	return s.remove(id)
}

// Close ends the connections with a reason and closes all files. The uploads
// can go on when the store is opened again.
func (s *Store) Close(cause error) {
	s.mu.Lock()
	all := s.uploads
	s.uploads, s.closed = map[string]*stored{}, cause
	s.mu.Unlock()
	for _, u := range all {
		u.Stop(cause)
	}
	s.root.Close()
}

// Open starts an upload of a user or goes on with one.
func (s *Store) Open(user string) Open {
	return func(ctx context.Context, start Start) (Target, context.Context, func(bool), error) {
		u, err := s.find(start, user)
		if err != nil {
			return nil, nil, nil, err
		}
		if u.result != nil {
			return u, ctx, func(bool) {}, nil
		}
		ctx, free := u.Take(ctx)
		s.mu.Lock()
		current, closed := s.uploads[u.id] == u, s.closed
		s.mu.Unlock()
		if !current { // it was finished or deleted while this one waited
			free()
			if r := s.result(u.id); r != nil {
				return &stored{result: r}, ctx, func(bool) {}, nil
			}
			if closed != nil {
				return nil, nil, nil, closed
			}
			return nil, nil, nil, ErrDeleted
		}
		s.expect(u, false)
		u.ctx = ctx
		if err := u.open(); err != nil {
			err = u.explain(err)
			u.close()
			free()
			return nil, nil, nil, err
		}
		s.o.Changed()
		return u, ctx, func(back bool) {
			u.close()
			s.mu.Lock()
			u.used = time.Now()
			s.mu.Unlock()
			s.expect(u, back)
			free()
			s.o.Changed()
			if back {
				time.AfterFunc(comeBack, s.o.Changed)
			}
		}, nil
	}
}

// expect notes whether the page of an upload will be back soon.
func (s *Store) expect(u *stored, back bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u.back = time.Time{}
	if back {
		u.back = time.Now().Add(comeBack)
	}
}

func (s *Store) result(id string) *Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.finished {
		if f.id == id {
			return &f.result
		}
	}
	return nil
}

func (s *Store) find(start Start, user string) (*stored, error) {
	if r := s.result(start.ID); r != nil {
		return &stored{result: r}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed != nil {
		return nil, s.closed
	}
	if u := s.uploads[start.ID]; u != nil {
		if u.info.Size != start.Size {
			return nil, errors.New("this is not the same file, its size is different")
		}
		return u, nil
	}
	switch {
	case start.Again:
		return nil, ErrDeleted
	case !uploadID.MatchString(start.ID):
		return nil, errors.New("the upload has no valid ID")
	case !validName(start.Name):
		return nil, errors.New("invalid file name")
	case start.Size < 0 || start.Size > maxSize:
		return nil, errors.New("the file is too large")
	}
	info := Info{Name: start.Name, Folder: start.Folder, Size: start.Size, Replace: start.Replace, User: user, Started: time.Now()}
	missing := int64(0)
	if !s.o.Reserve {
		for _, u := range s.uploads {
			missing += u.info.Size - u.have()
		}
	}
	if err := s.o.Check(&info, missing); err != nil {
		return nil, err
	}
	u := &stored{s: s, id: start.ID, info: info, used: time.Now()}
	if err := u.create(); err != nil {
		_ = s.remove(u.id)
		return nil, u.explain(err)
	}
	s.uploads[u.id] = u
	return u, nil
}

/* ---- One upload ---- */

func (u *stored) create() error {
	raw, err := json.Marshal(u.info)
	if err != nil {
		return err
	}
	root := u.s.root
	if err := root.MkdirAll(u.path(""), 0755); err != nil {
		return err
	}
	data, err := root.Create(u.path("data"))
	if err != nil {
		return err
	}
	defer data.Close()
	if u.s.o.Reserve { // now and not when most of it was sent already
		if err := reserve(data, u.info.Size); err != nil {
			return err
		}
	}
	if err := root.WriteFile(u.path("hashes"), nil, 0644); err != nil {
		return err
	}
	return root.WriteFile(u.path("info.json"), raw, 0644)
}

func (u *stored) open() (err error) {
	if u.sums, err = u.openFile("hashes", os.O_RDWR); err != nil {
		return err
	}
	if u.data, err = u.openFile("data", os.O_RDWR); err != nil {
		return err
	}
	sums, err := u.sums.Stat()
	if err != nil {
		return err
	}
	data, err := u.data.Stat()
	if err != nil {
		return err
	}
	if data.Size() > u.info.Size {
		if err := u.data.Truncate(u.info.Size); err != nil {
			return err
		}
	}
	have := chunksHere(u.info.Size, sums.Size(), data.Size())
	u.hashes = make([]byte, have*sha256.Size)
	if _, err := io.ReadFull(u.sums, u.hashes); err != nil {
		return err
	}
	u.setSafe(have)
	return nil
}

func (u *stored) close() {
	for _, f := range []*os.File{u.data, u.sums} {
		if f != nil {
			f.Close()
		}
	}
	u.data, u.sums, u.hashes = nil, nil, nil
}

// explain says what a problem with the disk means for the page.
func (u *stored) explain(err error) error {
	if isFull(err) {
		return fmt.Errorf("there is no space left on %s", u.s.o.Disk)
	}
	if u.s.o.Removable && u.ctx != nil {
		// "input/output error" can mean that it was pulled out
		select {
		case <-u.ctx.Done():
			return context.Cause(u.ctx)
		case <-time.After(leaveTime):
		}
	}
	return u.s.o.Explain(err)
}

func (u *stored) setSafe(chunks int) {
	u.s.mu.Lock()
	u.safe = chunks
	u.s.mu.Unlock()
}

func (u *stored) chunks() int { return len(u.hashes) / sha256.Size }

// State tells what is here.
func (u *stored) State() State {
	return State{ID: u.id, Have: u.chunks(), Hashes: u.hashes, Done: u.result}
}

// Begin forgets everything behind the first n chunks.
func (u *stored) Begin(n int) error {
	if n == u.chunks() {
		return nil
	}
	if err := u.sums.Truncate(int64(n) * sha256.Size); err != nil {
		return u.explain(err)
	}
	u.hashes = u.hashes[:n*sha256.Size]
	u.checked = 0 // a bad disk may damage other parts while it writes these again
	u.setSafe(n)
	return nil
}

func (u *stored) Write(n int, data []byte, sum [sha256.Size]byte) error {
	if n != u.chunks() || n >= Chunks(u.info.Size) || len(data) != ChunkLen(u.info.Size, n) {
		return errors.New("the file does not have the size that was announced")
	}
	if err := u.s.o.Pace(u.ctx, int64(len(data))); err != nil {
		return err
	}
	if _, err := u.data.WriteAt(data, int64(n)*ChunkSize); err != nil {
		return u.explain(err)
	}
	u.hashes = append(u.hashes, sum[:]...)
	return nil
}

func (u *stored) Flush(written func(int64)) error {
	u.s.mu.Lock()
	from := u.safe
	u.s.mu.Unlock()
	if from == u.chunks() {
		return nil
	}
	start := int64(from) * ChunkSize
	u.s.disk.Lock()
	err := flush(u.data, start, min(int64(u.chunks())*ChunkSize, u.info.Size)-start, func(n int64) { written(start + n) })
	if err == nil {
		_, err = u.sums.WriteAt(u.hashes[from*sha256.Size:], int64(from)*sha256.Size)
	}
	u.s.disk.Unlock()
	if err != nil {
		return u.explain(err)
	}
	u.setSafe(u.chunks())
	return nil
}

// Finish reads everything back from the disk and gives the file its name.
func (u *stored) Finish(ctx context.Context, want string, progress func(int64)) (Result, error) {
	if missing := Chunks(u.info.Size) - u.chunks(); missing != 0 {
		return Result{}, fmt.Errorf("%w: %d chunks are missing", ErrAgain, missing)
	}
	if sum := sha256.Sum256(u.hashes); hex.EncodeToString(sum[:]) != want {
		return Result{}, errors.New("the file is not the same as at the beginning of the upload, delete the upload and start again")
	}
	if err := u.check(ctx, progress); err != nil {
		return Result{}, err
	}
	u.data.Close() // before it gets its name
	return u.keep(hex.EncodeToString(u.whole.Sum(nil)))
}

// check compares the data on the disk with the hashes. If it is interrupted,
// it goes on at the same place next time.
func (u *stored) check(ctx context.Context, progress func(int64)) error {
	if u.checked == 0 {
		u.whole = sha256.New()
	}
	at := int64(u.checked) * ChunkSize
	forget(u.data, at, u.info.Size-at) // the memory would only say what was sent
	buffer := make([]byte, min(ChunkSize, u.info.Size))
	for ; u.checked < u.chunks(); u.checked++ {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		n, at := u.checked, int64(u.checked)*ChunkSize
		data := buffer[:ChunkLen(u.info.Size, n)]
		if err := u.s.o.Pace(ctx, int64(len(data))); err != nil {
			return err
		}
		_, err := u.data.ReadAt(data, at)
		if err == nil || err == io.EOF {
			if sum := sha256.Sum256(data); string(sum[:]) == string(u.hashes[n*sha256.Size:(n+1)*sha256.Size]) {
				u.whole.Write(data)
				forget(u.data, at, int64(len(data)))
				progress(at + int64(len(data)))
				continue
			}
		} else if u.s.o.Removable {
			return u.explain(err)
		}
		if u.damaged++; u.damaged > maxDamaged {
			return fmt.Errorf("%s changes the data, it may be broken", u.s.o.Disk)
		}
		if err := u.Begin(n); err != nil {
			return err
		}
		return ErrDamaged
	}
	return nil
}

// keep moves a checked file to its place.
func (u *stored) keep(sum string) (Result, error) {
	s := u.s
	s.mu.Lock()
	if s.uploads[u.id] != u {
		defer s.mu.Unlock()
		if s.closed != nil {
			return Result{}, s.closed
		}
		return Result{}, ErrDeleted
	}
	name, err := s.o.Keep(u.path("data"), u.info, sum)
	if err != nil {
		s.mu.Unlock()
		return Result{}, u.explain(err)
	}
	delete(s.uploads, u.id)
	u.result = &Result{Name: name, SHA256: sum, Size: u.info.Size}
	s.finished = append(s.finished, finished{u.id, *u.result})
	if len(s.finished) > keepFinished {
		s.finished = s.finished[1:]
	}
	s.mu.Unlock()
	u.sums.Close()
	_ = s.remove(u.id)
	if s.o.Sync != nil {
		s.disk.Lock()
		err := s.o.Sync()
		s.disk.Unlock()
		if err != nil {
			return Result{}, u.explain(err)
		}
	}
	return *u.result, nil
}
