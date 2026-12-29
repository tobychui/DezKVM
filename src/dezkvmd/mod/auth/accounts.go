package auth

/*
	accounts.go - what admins do with the accounts

	Every change also reaches what the user has open: logins end or go on with
	the new permissions, see follow.go.
*/

import (
	"errors"
	"slices"
	"strings"
)

var (
	errNoUser = errors.New("the user does not exist any more")
	// ErrLastAdmin keeps the last admin.
	ErrLastAdmin = errors.New("this is the last admin, so make somebody else an admin first")
)

// Account is what an admin sets for a user.
type Account struct {
	Name     string                  `json:"name"`
	Role     Role                    `json:"role"`
	Ports    map[string][]Permission `json:"ports"`    // operators only
	Terminal bool                    `json:"terminal"` // operators only
	Password string                  `json:"password"` // of an existing user: "" keeps the old one
}

// check brings the account in order, or tells what is wrong with it.
func (c *Account) check() error {
	c.Name = strings.TrimSpace(c.Name)
	if err := checkUserName(c.Name); err != nil {
		return err
	}
	switch c.Role {
	case RoleAdmin:
		c.Ports, c.Terminal = nil, false // may do everything anyway
	case RoleOperator:
		if err := CheckPorts(c.Ports); err != nil {
			return err
		}
		for port, given := range c.Ports {
			if len(given) == 0 {
				delete(c.Ports, port)
			}
		}
	default:
		return errors.New("choose whether this is an admin or an operator")
	}
	return nil
}

// Users lists all accounts by name.
func (a *AuthManager) Users() []User {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := []User{}
	for _, u := range a.users {
		list = append(list, *u)
	}
	slices.SortFunc(list, func(x, y User) int { return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)) })
	return list
}

// AddUser makes an account.
func (a *AuthManager) AddUser(c Account) (User, error) {
	if err := c.check(); err != nil {
		return User{}, err
	}
	hash, err := hashPassword(c.Password)
	if err != nil {
		return User{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	u, err := a.addUserLocked(User{Name: c.Name, Role: c.Role, Password: hash, Ports: c.Ports, Terminal: c.Terminal})
	if err != nil {
		return User{}, err
	}
	return *u, nil
}

// ChangeUser replaces an account. A new password ends all logins of the user.
// by is the admin who does it, and cannot give up the own role.
func (a *AuthManager) ChangeUser(by *User, id string, c Account) (User, error) {
	if err := c.check(); err != nil {
		return User{}, err
	}
	hash := ""
	if c.Password != "" {
		var err error
		if hash, err = hashPassword(c.Password); err != nil {
			return User{}, err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	u := a.users[id]
	if u == nil {
		return User{}, errNoUser
	}
	if other := a.userByNameLocked(c.Name); other != nil && other != u {
		return User{}, errors.New("there is a user with this name already")
	}
	if u.Role == RoleAdmin && c.Role != RoleAdmin {
		if a.lastAdminLocked(u) {
			return User{}, ErrLastAdmin
		}
		if by != nil && by.ID == id {
			return User{}, errors.New("you cannot make yourself an operator, another admin has to do that")
		}
	}
	next := *u
	next.Name, next.Role, next.Ports, next.Terminal = c.Name, c.Role, c.Ports, c.Terminal
	if hash != "" {
		if by != nil && by.ID == id {
			return User{}, errors.New("change your own password in your account, where the old one is asked for")
		}
		next.Password = hash
	}
	if err := a.db.Put(UserBucket, id, next); err != nil {
		return User{}, err
	}
	a.users[id] = &next
	if hash != "" {
		a.revokeLoginsLocked(id, "")
	}
	a.recheckLocked()
	return next, nil
}

// DeleteUser removes an account with its logins and access tokens. The result
// has the tokens that ended.
func (a *AuthManager) DeleteUser(by *User, id string) (User, []Token, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	u := a.users[id]
	switch {
	case u == nil:
		return User{}, nil, errNoUser
	case a.lastAdminLocked(u):
		return User{}, nil, ErrLastAdmin
	case by != nil && by.ID == id:
		return User{}, nil, errors.New("you cannot remove your own account, another admin has to do that")
	}
	// Without the user the tokens and logins are worth nothing, whatever
	// happens after this
	if err := a.db.Delete(UserBucket, id); err != nil {
		return User{}, nil, err
	}
	delete(a.users, id)
	var ended []Token
	var keys []string
	for key, t := range a.tokens {
		if t.User == id {
			ended, keys = append(ended, *t), append(keys, key)
			delete(a.tokens, key)
		}
	}
	if err := a.db.Delete(TokenBucket, keys...); err != nil {
		a.logf("Auth: could not remove the access tokens of %s: %v", u.Name, err)
	}
	a.revokeLoginsLocked(id, "")
	a.recheckLocked()
	return *u, ended, nil
}

// TokensOf lists the access tokens that belong to a user.
func (a *AuthManager) TokensOf(userID string) []Token {
	a.mu.Lock()
	defer a.mu.Unlock()
	var list []Token
	for _, t := range a.tokens {
		if t.User == userID {
			list = append(list, *t)
		}
	}
	return list
}

func (a *AuthManager) lastAdminLocked(u *User) bool {
	if u.Role != RoleAdmin {
		return false
	}
	for _, other := range a.users {
		if other != u && other.Role == RoleAdmin {
			return false
		}
	}
	return true
}
