// Package user is the worked example service: action implementations over a
// tiny in-memory Store, wired onto the generated UserService dispatcher via the
// builder. It demonstrates the toolkit end to end and is exercised hermetically
// by e2e_test.go over bufconn.
package user

import (
	"context"
	"errors"
	"sync"
)

// ErrDuplicate is returned by Store.Insert when the email already exists.
var ErrDuplicate = errors.New("user: duplicate email")

// ErrNotFound is returned by Store.Get when no user has the given id.
var ErrNotFound = errors.New("user: not found")

// Record is a stored user.
type Record struct {
	ID    string
	Email string
	Name  string
}

// Store is the example persistence dependency injected into the actions. This
// in-memory implementation is intentionally trivial; a real service would back
// it with a database.
type Store struct {
	mu      sync.Mutex
	seq     int
	byID    map[string]Record
	byEmail map[string]string // email -> id
}

// NewStore returns an empty in-memory Store.
func NewStore() *Store {
	return &Store{
		byID:    make(map[string]Record),
		byEmail: make(map[string]string),
	}
}

// Insert stores a new user and returns its generated id, or ErrDuplicate if the
// email is already taken.
func (s *Store) Insert(_ context.Context, email, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byEmail[email]; ok {
		return "", ErrDuplicate
	}
	s.seq++
	id := userID(s.seq)
	s.byID[id] = Record{ID: id, Email: email, Name: name}
	s.byEmail[email] = id
	return id, nil
}

// Get returns the user with the given id, or ErrNotFound.
func (s *Store) Get(_ context.Context, id string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.byID[id]
	if !ok {
		return Record{}, ErrNotFound
	}
	return r, nil
}

// userID renders a deterministic id from a sequence number.
func userID(n int) string {
	return "user-" + itoa(n)
}

// itoa avoids pulling strconv for a single small-int conversion.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
