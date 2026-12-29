package auth

/*
	users.go - accounts and what they may do

	Admins may do everything. Operators get single functions on single ports,
	plus the terminal if an admin allows it. Every request is checked against
	the user who sent it, see check.go.
*/

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// UserBucket holds the users. It is part of a settings backup.
const UserBucket = "users"

// Role of a user.
type Role string

const (
	RoleAdmin    Role = "admin"
	RoleOperator Role = "operator"
)

// Permission is one group of functions.
type Permission string

const (
	// Given per port
	See   Permission = "see"   // picture, sound, state
	Input Permission = "input" // keyboard, mouse, video settings
	Files Permission = "files" // files on the USB drive and which side has it
	Power Permission = "power" // power and reset button, erasing the USB drive

	// Given for the whole host
	Terminal       Permission = "terminal"
	Administration Permission = "administration" // admins only
)

// AllPorts stands for every port in User.Ports.
const AllPorts = "*"

const (
	// MinPasswordLength is counted in characters.
	MinPasswordLength = 4
	// maxPasswordBytes is what bcrypt can take.
	maxPasswordBytes = 72

	defaultAdminName = "admin"
	maxUsers         = 256
)

// User is one account.
type User struct {
	ID       string                  `json:"id"`
	Name     string                  `json:"name"`
	Role     Role                    `json:"role"`
	Password string                  `json:"password"`           // bcrypt hash
	Ports    map[string][]Permission `json:"ports,omitempty"`    // operators: port ID or AllPorts -> permissions
	Terminal bool                    `json:"terminal,omitempty"` // operators: may open the terminal
	Created  time.Time               `json:"created"`
}

// May reports whether the user has the permission. port is ignored for
// Terminal and Administration.
func (u *User) May(p Permission, port string) bool {
	if u == nil {
		return false
	}
	if u.Role == RoleAdmin {
		return true
	}
	switch p {
	case Administration:
		return false
	case Terminal:
		return u.Terminal
	}
	return has(u.Ports[AllPorts], p) || (port != "" && port != AllPorts && has(u.Ports[port], p))
}

// NameOrNone returns the name, "" without a user.
func (u *User) NameOrNone() string {
	if u == nil {
		return ""
	}
	return u.Name
}

// MayOnAllPorts reports whether the user has the permission on every one of
// the ports.
func (u *User) MayOnAllPorts(p Permission, ports []string) bool {
	for _, port := range ports {
		if !u.May(p, port) {
			return false
		}
	}
	return u != nil
}

// MayOnAnyPort reports whether the user has the permission on at least one
// port, for things that are shared between ports.
func (u *User) MayOnAnyPort(p Permission) bool {
	if u == nil {
		return false
	}
	if u.Role == RoleAdmin {
		return true
	}
	for _, given := range u.Ports {
		if has(given, p) {
			return true
		}
	}
	return false
}

func has(given []Permission, p Permission) bool {
	for _, g := range given {
		if g == p {
			return true
		}
	}
	return false
}

var userNamePattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._@-]{0,31}$`)

func checkUserName(name string) error {
	if !userNamePattern.MatchString(name) {
		return errors.New("the user name needs 1 to 32 letters, digits or . _ - @ and must start with a letter or digit")
	}
	return nil
}

// CheckPassword reports why a password cannot be used.
func CheckPassword(password string) error {
	if len([]rune(password)) < MinPasswordLength {
		return fmt.Errorf("the password needs at least %d characters", MinPasswordLength)
	}
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("the password can have at most %d bytes", maxPasswordBytes)
	}
	return nil
}

func hashPassword(password string) (string, error) {
	if err := CheckPassword(password); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	return string(hash), err
}

// loadUsersLocked reads the users from the settings file.
func (a *AuthManager) loadUsersLocked() error {
	users := map[string]*User{}
	err := a.db.Each(UserBucket, func(key string, value json.RawMessage) error {
		u := &User{}
		if err := json.Unmarshal(value, u); err != nil {
			return fmt.Errorf("user %s: %w", key, err)
		}
		users[key] = u
		return nil
	})
	if err != nil {
		return err
	}
	a.users = users
	return nil
}

// CheckBackupUsers reports whether the users of a backup can be used: without
// an admin nobody could log in after restoring it.
func CheckBackupUsers(values map[string]json.RawMessage) error {
	for _, raw := range values {
		var u User
		if err := json.Unmarshal(raw, &u); err != nil {
			return errors.New("the backup has an unusable user")
		}
		if _, err := bcrypt.Cost([]byte(u.Password)); err == nil && u.Role == RoleAdmin && checkUserName(u.Name) == nil {
			return nil
		}
	}
	return errors.New("the backup has no admin who could log in")
}

func (a *AuthManager) userByNameLocked(name string) *User {
	for _, u := range a.users {
		if strings.EqualFold(u.Name, name) {
			return u
		}
	}
	return nil
}

// NameOf returns the name of the user with this ID, "" if there is none.
func (a *AuthManager) NameOf(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.users[id].NameOrNone()
}

// FindUser returns the user with this name, nil without one.
func (a *AuthManager) FindUser(name string) *User {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.userByNameLocked(name)
}

// firstAdminLocked returns the oldest admin, nil without any.
func (a *AuthManager) firstAdminLocked() *User {
	var admins []*User
	for _, u := range a.users {
		if u.Role == RoleAdmin {
			admins = append(admins, u)
		}
	}
	if len(admins) == 0 {
		return nil
	}
	sort.Slice(admins, func(i, j int) bool { return admins[i].Created.Before(admins[j].Created) })
	return admins[0]
}

// HasAdmin reports whether an admin exists. Without one, only the first-start
// page is served.
func (a *AuthManager) HasAdmin() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.firstAdminLocked() != nil
}

func (a *AuthManager) createUserLocked(name, password string, role Role) (*User, error) {
	if err := checkUserName(name); err != nil {
		return nil, err
	}
	hash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	return a.addUserLocked(User{Name: name, Role: role, Password: hash})
}

// addUserLocked stores a checked account.
func (a *AuthManager) addUserLocked(u User) (*User, error) {
	if a.userByNameLocked(u.Name) != nil {
		return nil, fmt.Errorf("the user %q exists already", u.Name)
	}
	if len(a.users) >= maxUsers {
		return nil, errors.New("there are too many users")
	}
	u.ID, u.Created = uuid.NewString(), a.now().UTC()
	if err := a.db.Put(UserBucket, u.ID, u); err != nil {
		return nil, err
	}
	a.users[u.ID] = &u
	return &u, nil
}

// storePassword replaces the password of a user and ends the user's logins,
// except the one with the token keep.
func (a *AuthManager) storePassword(userID, password, keep string) error {
	hash, err := hashPassword(password)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	u := a.users[userID]
	if u == nil {
		return errNoUser
	}
	next := *u
	next.Password = hash
	if err := a.db.Put(UserBucket, next.ID, next); err != nil {
		return err
	}
	a.users[next.ID] = &next
	a.revokeLoginsLocked(userID, keep)
	return nil
}

// SetPassword sets the password of the named user without asking for the old
// one, for -mode=setpw. An empty name means the first admin, who is created if
// there is none. It returns the name of the user.
func (a *AuthManager) SetPassword(name, password string) (string, error) {
	a.mu.Lock()
	var u *User
	if name != "" {
		u = a.userByNameLocked(name)
	} else {
		u = a.firstAdminLocked()
	}
	if u == nil {
		defer a.mu.Unlock()
		if a.firstAdminLocked() != nil {
			return "", fmt.Errorf("there is no user %q", name)
		}
		if name == "" {
			name = defaultAdminName
		}
		u, err := a.createUserLocked(name, password, RoleAdmin)
		if err != nil {
			return "", err
		}
		return u.Name, nil
	}
	a.mu.Unlock()
	return u.Name, a.storePassword(u.ID, password, "")
}
