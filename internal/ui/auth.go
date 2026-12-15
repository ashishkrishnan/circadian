package ui

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// Role is what an identity may do. A viewer reads; an operator also starts
// runs; an admin also changes the model, users and tokens.
type Role string

// Roles, from least to most able.
const (
	Viewer   Role = "viewer"
	Operator Role = "operator"
	Admin    Role = "admin"
)

func (r Role) rank() int {
	switch r {
	case Viewer:
		return 1
	case Operator:
		return 2
	case Admin:
		return 3
	}
	return 0
}

// Allows reports whether the role is at least need.
func (r Role) Allows(need Role) bool { return r.rank() >= need.rank() && need.rank() > 0 }

// Identity is who a request comes from. Via is session, token or header.
type Identity struct {
	Name string `json:"name"`
	Role Role   `json:"role"`
	Via  string `json:"via"`
}

// User is a local account.
type User struct {
	Name string `json:"name"`
	Role Role   `json:"role"`
	Hash string `json:"hash,omitempty"`
}

// Token is an API token. Only its hash is stored.
type Token struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Role    Role      `json:"role"`
	Owner   string    `json:"owner"`
	Created time.Time `json:"created"`
	Hash    string    `json:"hash,omitempty"`
}

// AuditEntry is one line of the audit log.
type AuditEntry struct {
	Time   time.Time `json:"time"`
	Actor  string    `json:"actor"`
	Role   Role      `json:"role,omitempty"`
	Action string    `json:"action"`
	Detail string    `json:"detail,omitempty"`
	Remote string    `json:"remote,omitempty"`
}

// Auth holds accounts, tokens, sessions and the audit log. Accounts and
// tokens are kept in auth.json and the audit log in audit.jsonl, both in
// Dir.
type Auth struct {
	// Dir is where auth.json and audit.jsonl live.
	Dir string
	// TrustedHeader names a request header that carries the user name set
	// by an access proxy. It is believed only for requests that come from
	// TrustedProxies. A user not in the local accounts gets TrustedRole.
	TrustedHeader  string
	TrustedProxies []netip.Prefix
	TrustedRole    Role
	// SessionTTL is how long a login lasts; 12 hours if zero.
	SessionTTL time.Duration
	Now        func() time.Time

	mu       sync.Mutex
	loaded   bool
	users    []User
	tokens   []Token
	sessions map[string]session
	failures map[string][]time.Time
}

type session struct {
	id      Identity
	expires time.Time
}

type authFile struct {
	Users  []User  `json:"users"`
	Tokens []Token `json:"tokens"`
}

var (
	errBadLogin  = errors.New("wrong name or password")
	errTooMany   = errors.New("too many failed logins; wait a minute")
	userName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@-]{0,63}$`)
	tokenPrefix  = "rgk_"
	sessionName  = "circadian_session"
	minPassword  = 10
	argonTime    = uint32(2)
	argonMemory  = uint32(19 * 1024)
	argonThreads = uint8(1)
)

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Auth) load() error {
	if a.loaded {
		return nil
	}
	a.sessions = map[string]session{}
	a.failures = map[string][]time.Time{}
	data, err := os.ReadFile(filepath.Join(a.Dir, "auth.json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		var f authFile
		if err := json.Unmarshal(data, &f); err != nil {
			return fmt.Errorf("auth.json: %w", err)
		}
		a.users, a.tokens = f.Users, f.Tokens
	}
	a.loaded = true
	return nil
}

func (a *Auth) save() error {
	data, err := json.MarshalIndent(authFile{Users: a.users, Tokens: a.tokens}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(a.Dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(a.Dir, "auth.json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(a.Dir, "auth.json"))
}

func (a *Auth) locked(f func() error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.load(); err != nil {
		return err
	}
	return f()
}

// SetupNeeded reports whether there is no account yet.
func (a *Auth) SetupNeeded() bool {
	needed := false
	_ = a.locked(func() error {
		needed = len(a.users) == 0
		return nil
	})
	return needed
}

// Setup creates the first account, an admin. It fails once any account
// exists.
func (a *Auth) Setup(name, password string) error {
	return a.locked(func() error {
		if len(a.users) > 0 {
			return errors.New("setup has already been done")
		}
		return a.putUser(name, password, Admin)
	})
}

// PutUser creates an account or changes its role and, when password is
// not empty, its password. The last admin cannot be demoted.
func (a *Auth) PutUser(name, password string, role Role) error {
	return a.locked(func() error { return a.putUser(name, password, role) })
}

func (a *Auth) putUser(name, password string, role Role) error {
	if !userName.MatchString(name) {
		return errors.New("a name is 1 to 64 letters, digits, dots, dashes, underscores or @")
	}
	if role.rank() == 0 {
		return fmt.Errorf("unknown role %q", role)
	}
	i := a.userIndex(name)
	if i < 0 && password == "" {
		return errors.New("a new account needs a password")
	}
	hash := ""
	if password != "" {
		if len(password) < minPassword {
			return fmt.Errorf("a password is at least %d characters", minPassword)
		}
		var err error
		if hash, err = hashPassword(password); err != nil {
			return err
		}
	}
	if i < 0 {
		a.users = append(a.users, User{Name: name, Role: role, Hash: hash})
		return a.save()
	}
	if a.users[i].Role == Admin && role != Admin && a.admins() == 1 {
		return errors.New("the last admin cannot be demoted")
	}
	a.users[i].Role = role
	if hash != "" {
		a.users[i].Hash = hash
	}
	a.dropSessions(name)
	return a.save()
}

// DeleteUser removes an account, its sessions and its tokens. The last
// admin cannot be removed.
func (a *Auth) DeleteUser(name string) error {
	return a.locked(func() error {
		i := a.userIndex(name)
		if i < 0 {
			return errors.New("no such account")
		}
		if a.users[i].Role == Admin && a.admins() == 1 {
			return errors.New("the last admin cannot be removed")
		}
		a.users = append(a.users[:i], a.users[i+1:]...)
		kept := a.tokens[:0]
		for _, t := range a.tokens {
			if t.Owner != name {
				kept = append(kept, t)
			}
		}
		a.tokens = kept
		a.dropSessions(name)
		return a.save()
	})
}

// Users lists the accounts, without their password hashes.
func (a *Auth) Users() []User {
	var out []User
	_ = a.locked(func() error {
		for _, u := range a.users {
			out = append(out, User{Name: u.Name, Role: u.Role})
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (a *Auth) userIndex(name string) int {
	for i, u := range a.users {
		if u.Name == name {
			return i
		}
	}
	return -1
}

func (a *Auth) admins() int {
	n := 0
	for _, u := range a.users {
		if u.Role == Admin {
			n++
		}
	}
	return n
}

func (a *Auth) dropSessions(name string) {
	for key, s := range a.sessions {
		if s.id.Name == name {
			delete(a.sessions, key)
		}
	}
}

// Login checks a password and returns a new session key.
func (a *Auth) Login(name, password, remote string) (string, error) {
	var key string
	err := a.locked(func() error {
		now := a.now()
		recent := a.failures[remote][:0]
		for _, t := range a.failures[remote] {
			if now.Sub(t) < time.Minute {
				recent = append(recent, t)
			}
		}
		a.failures[remote] = recent
		if len(recent) >= 10 {
			return errTooMany
		}
		i := a.userIndex(name)
		hash := "$argon2id$v=19$m=19456,t=2,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
		if i >= 0 {
			hash = a.users[i].Hash
		}
		if !checkPassword(hash, password) || i < 0 {
			a.failures[remote] = append(a.failures[remote], now)
			return errBadLogin
		}
		key = a.startSession(Identity{Name: name, Role: a.users[i].Role, Via: "session"})
		return nil
	})
	return key, err
}

func (a *Auth) startSession(id Identity) string {
	ttl := a.SessionTTL
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	key := randomString(32)
	a.sessions[key] = session{id: id, expires: a.now().Add(ttl)}
	return key
}

// StartSession opens a session for an identity proved some other way,
// such as single sign-on.
func (a *Auth) StartSession(id Identity) (string, error) {
	var key string
	err := a.locked(func() error {
		id.Via = "session"
		key = a.startSession(id)
		return nil
	})
	return key, err
}

// Logout ends a session.
func (a *Auth) Logout(key string) {
	_ = a.locked(func() error {
		delete(a.sessions, key)
		return nil
	})
}

// NewToken creates an API token and returns it with its secret, which is
// shown once and not stored.
func (a *Auth) NewToken(name string, role Role, owner string) (Token, string, error) {
	var tok Token
	var secret string
	err := a.locked(func() error {
		if strings.TrimSpace(name) == "" {
			return errors.New("a token needs a name")
		}
		if role.rank() == 0 {
			return fmt.Errorf("unknown role %q", role)
		}
		secret = tokenPrefix + randomString(32)
		sum := sha256.Sum256([]byte(secret))
		tok = Token{ID: randomString(6), Name: strings.TrimSpace(name), Role: role, Owner: owner, Created: a.now().UTC(), Hash: hex.EncodeToString(sum[:])}
		a.tokens = append(a.tokens, tok)
		return a.save()
	})
	tok.Hash = ""
	return tok, secret, err
}

// DeleteToken revokes a token.
func (a *Auth) DeleteToken(id string) error {
	return a.locked(func() error {
		for i, t := range a.tokens {
			if t.ID == id {
				a.tokens = append(a.tokens[:i], a.tokens[i+1:]...)
				return a.save()
			}
		}
		return errors.New("no such token")
	})
}

// Tokens lists the API tokens, without their hashes.
func (a *Auth) Tokens() []Token {
	out := []Token{}
	_ = a.locked(func() error {
		for _, t := range a.tokens {
			t.Hash = ""
			out = append(out, t)
		}
		return nil
	})
	return out
}

// Identify returns who a request comes from: a bearer token, then the
// trusted header, then the session cookie.
func (a *Auth) Identify(r *http.Request) (Identity, bool) {
	var id Identity
	found := false
	_ = a.locked(func() error {
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			sum := sha256.Sum256([]byte(strings.TrimSpace(bearer)))
			want := hex.EncodeToString(sum[:])
			for _, t := range a.tokens {
				if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(want)) == 1 {
					id, found = Identity{Name: t.Name, Role: t.Role, Via: "token"}, true
				}
			}
			return nil
		}
		if name := a.trustedName(r); name != "" {
			role := a.TrustedRole
			if role.rank() == 0 {
				role = Viewer
			}
			if i := a.userIndex(name); i >= 0 {
				role = a.users[i].Role
			}
			id, found = Identity{Name: name, Role: role, Via: "header"}, true
			return nil
		}
		c, err := r.Cookie(sessionName)
		if err != nil {
			return nil
		}
		s, ok := a.sessions[c.Value]
		if !ok || a.now().After(s.expires) {
			delete(a.sessions, c.Value)
			return nil
		}
		id, found = s.id, true
		return nil
	})
	return id, found
}

func (a *Auth) trustedName(r *http.Request) string {
	if a.TrustedHeader == "" {
		return ""
	}
	name := strings.TrimSpace(r.Header.Get(a.TrustedHeader))
	if name == "" || !userName.MatchString(name) {
		return ""
	}
	addr, err := netip.ParseAddr(remoteHost(r))
	if err != nil {
		return ""
	}
	for _, p := range a.TrustedProxies {
		if p.Contains(addr.Unmap()) {
			return name
		}
	}
	return ""
}

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Audit appends an entry to the audit log.
func (a *Auth) Audit(e AuditEntry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if e.Time.IsZero() {
		e.Time = a.now().UTC()
	}
	line, err := json.Marshal(e)
	if err != nil {
		return
	}
	if err := os.MkdirAll(a.Dir, 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(a.Dir, "audit.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.Write(append(line, '\n'))
}

// AuditLog returns the newest entries of the audit log, newest first.
func (a *Auth) AuditLog(limit int) []AuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []AuditEntry{}
	data, err := os.ReadFile(filepath.Join(a.Dir, "audit.jsonl"))
	if err != nil {
		return out
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
		var e AuditEntry
		if json.Unmarshal([]byte(lines[i]), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, 32)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func checkPassword(hash, password string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var memory, passes uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &passes, &threads); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || memory > 1<<20 || passes > 16 || threads == 0 {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, passes, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
