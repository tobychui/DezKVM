package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/db"
)

const (
	backupFormat  = "dezkvm-backup"
	backupVersion = 1

	// MaxBackupSize bounds an uploaded backup.
	MaxBackupSize = 8 << 20
)

// backupFile is the downloaded file. It holds password hashes, so it has to
// be kept as safe as the host itself.
type backupFile struct {
	Format  string      `json:"format"`
	Version int         `json:"version"`
	Created time.Time   `json:"created"`
	Buckets db.Contents `json:"buckets"`
}

// WriteBackup writes the host settings, the port units and the extra buckets
// (users) as one JSON file.
func (s *Store) WriteBackup(w io.Writer, extra ...string) error {
	contents, err := s.db.Export(append([]string{hostBucket, portBucket}, extra...))
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(backupFile{Format: backupFormat, Version: backupVersion, Created: time.Now().UTC(), Buckets: contents})
}

// ReadBackup checks a backup file without changing anything. Only the wanted
// buckets are returned, whatever else the file contains. Those in later may be
// missing, because there was no such thing yet when the backup was made.
func ReadBackup(r io.Reader, later []string, extra ...string) (db.Contents, error) {
	var file backupFile
	if err := json.NewDecoder(io.LimitReader(r, MaxBackupSize)).Decode(&file); err != nil {
		return nil, errors.New("this is not a DezKVM backup file")
	}
	if file.Format != backupFormat {
		return nil, errors.New("this is not a DezKVM backup file")
	}
	if file.Version != backupVersion {
		return nil, fmt.Errorf("the backup has version %d, this dezkvmd reads version %d", file.Version, backupVersion)
	}
	out := db.Contents{}
	for _, name := range append([]string{hostBucket, portBucket}, extra...) {
		if file.Buckets[name] == nil {
			return nil, fmt.Errorf("the backup is incomplete, %q is missing", name)
		}
		out[name] = file.Buckets[name]
	}
	for _, name := range later {
		if file.Buckets[name] != nil {
			out[name] = file.Buckets[name]
		}
	}

	host := defaultHost() // for settings that did not exist yet when it was made
	if err := json.Unmarshal(out[hostBucket][hostKey], &host); err != nil {
		return nil, errors.New("the backup has no usable host settings")
	}
	if err := CheckHost(host); err != nil {
		return nil, fmt.Errorf("host settings in the backup: %w", err)
	}
	for id, raw := range out[portBucket] {
		var p Port
		if err := json.Unmarshal(raw, &p); err != nil || CheckName(p.Name) != nil {
			return nil, fmt.Errorf("the backup has unusable settings for port %s", id)
		}
	}
	return out, nil
}
