package db

/*
	db - the one settings file of dezkvmd (config/dezkvm.db)

	A bbolt database whose values are all JSON, grouped in buckets. bbolt locks
	the file, so only one process can have it open at a time.
*/

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.etcd.io/bbolt"
	berrors "go.etcd.io/bbolt/errors"
)

// ErrInUse is returned by Open when another process has the file open.
var ErrInUse = errors.New("the settings file is in use, most likely by a running dezkvmd")

// Contents is a set of buckets with their keys and JSON values.
type Contents map[string]map[string]json.RawMessage

// DB is an open settings file. It is safe for concurrent use.
type DB struct {
	db *bbolt.DB
}

// Open opens the settings file, creating it if needed. It waits up to
// lockTimeout for another process to let go of it.
func Open(path string, lockTimeout time.Duration) (*DB, error) {
	b, err := bbolt.Open(path, 0600, &bbolt.Options{Timeout: lockTimeout})
	if errors.Is(err, berrors.ErrTimeout) {
		return nil, fmt.Errorf("%s: %w", path, ErrInUse)
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &DB{db: b}, nil
}

// Close closes the file.
func (d *DB) Close() error {
	return d.db.Close()
}

// Put stores value as JSON under key.
func (d *DB) Put(bucket, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return d.db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte(bucket))
		if err != nil {
			return err
		}
		return b.Put([]byte(key), raw)
	})
}

// Change stores all values as JSON and removes the keys in one step.
func (d *DB) Change(bucket string, values map[string]any, remove ...string) error {
	raw := make(map[string][]byte, len(values))
	for key, value := range values {
		var err error
		if raw[key], err = json.Marshal(value); err != nil {
			return err
		}
	}
	return d.db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte(bucket))
		if err != nil {
			return err
		}
		for key, value := range raw {
			if err := b.Put([]byte(key), value); err != nil {
				return err
			}
		}
		for _, key := range remove {
			if err := b.Delete([]byte(key)); err != nil {
				return err
			}
		}
		return nil
	})
}

// Get reads the value of key into value and reports whether the key exists.
func (d *DB) Get(bucket, key string, value any) (bool, error) {
	found := false
	err := d.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return nil
		}
		raw := b.Get([]byte(key))
		if raw == nil {
			return nil
		}
		found = true
		return json.Unmarshal(raw, value)
	})
	return found, err
}

// Delete removes the keys. Missing keys are not an error.
func (d *DB) Delete(bucket string, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	return d.db.Update(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return nil
		}
		for _, key := range keys {
			if err := b.Delete([]byte(key)); err != nil {
				return err
			}
		}
		return nil
	})
}

// Each calls fn for every key of the bucket, in key order. fn must not
// change the database.
func (d *DB) Each(bucket string, fn func(key string, value json.RawMessage) error) error {
	return d.db.View(func(tx *bbolt.Tx) error {
		b := tx.Bucket([]byte(bucket))
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			// k and v are only valid inside the transaction
			return fn(string(k), append(json.RawMessage(nil), v...))
		})
	})
}

// Export returns a consistent copy of the buckets.
func (d *DB) Export(buckets []string) (Contents, error) {
	out := Contents{}
	err := d.db.View(func(tx *bbolt.Tx) error {
		for _, name := range buckets {
			values := map[string]json.RawMessage{}
			out[name] = values
			b := tx.Bucket([]byte(name))
			if b == nil {
				continue
			}
			if err := b.ForEach(func(k, v []byte) error {
				values[string(k)] = append(json.RawMessage(nil), v...)
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// Import replaces the buckets in contents and empties the buckets in clear,
// all or nothing. Other buckets stay as they are.
func (d *DB) Import(contents Contents, clear ...string) error {
	return d.db.Update(func(tx *bbolt.Tx) error {
		reset := func(name string) (*bbolt.Bucket, error) {
			if err := tx.DeleteBucket([]byte(name)); err != nil && !errors.Is(err, berrors.ErrBucketNotFound) {
				return nil, err
			}
			return tx.CreateBucket([]byte(name))
		}
		for _, name := range clear {
			if _, err := reset(name); err != nil {
				return err
			}
		}
		for name, values := range contents {
			b, err := reset(name)
			if err != nil {
				return err
			}
			for key, value := range values {
				if err := b.Put([]byte(key), value); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
