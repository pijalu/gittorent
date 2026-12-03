// Copyright (C) 2026 Pierre Poissinger
// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/scrypt"
)

// Remote Basic authentication (plan/daemon.md §6): an operator-provisioned
// credential file whose records hold a salted, memory-hard (scrypt) password
// hash, verified by constant-time comparison, with per-user/source throttling
// on repeated failures. Credentials authorize daemon operations only; they
// are never repository signing identities and never relax client verification.

const (
	// scrypt parameters: memory-hard by construction (32 MiB per
	// verification at N=32768, r=8), the §6 requirement, and slow enough to
	// make online guessing expensive while keeping one verification well
	// under a second on ordinary hardware.
	scryptN = 32768
	scryptR = 8
	scryptP = 1
	// salt and derived authenticator lengths in bytes.
	saltLen = 32
	keyLen  = 32
	// credentialFileFormat is the only format this build reads.
	credentialFileFormat = 1
)

// ErrBadCredentialFile reports a credential file that is unreadable, corrupt,
// an unsupported format, or holds no usable records: the daemon refuses to
// enable remote access with a broken policy rather than guessing.
var ErrBadCredentialFile = errors.New("invalid remote credential file")

// CredentialRecord is one provisioned Basic credential. Hash is the scrypt
// derived authenticator; Salt is per record, so identical passwords produce
// unrelated material. The plaintext password is never stored anywhere.
type CredentialRecord struct {
	User    string `json:"user"`
	Enabled bool   `json:"enabled"`
	Admin   bool   `json:"admin"`
	// KDF parameters are stored per record so provisioning can evolve
	// without breaking older files.
	N      int    `json:"n"`
	R      int    `json:"r"`
	P      int    `json:"p"`
	Salt   []byte `json:"salt"`
	Hash   []byte `json:"hash"`
	Scrypt int    `json:"-"`
}

// String renders the record for logs and diagnostics. §6 forbids the hash,
// the salt, or any password material in that output, so it names only the
// identity and role.
func (r CredentialRecord) String() string {
	role := "client"
	if r.Admin {
		role = "admin"
	}
	state := "enabled"
	if !r.Enabled {
		state = "disabled"
	}
	return fmt.Sprintf("%s (%s, %s)", r.User, role, state)
}

// NewCredentialRecord derives one record from a plaintext password with a
// fresh random salt.
func NewCredentialRecord(user, password string, admin bool) CredentialRecord {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		// The only failure is entropy exhaustion; without it no secure
		// record exists, so panic rather than store a guessable one.
		panic("remote credentials: entropy unavailable: " + err.Error())
	}
	return CredentialRecord{
		User:    user,
		Enabled: true,
		Admin:   admin,
		N:       scryptN,
		R:       scryptR,
		P:       scryptP,
		Salt:    salt,
		Hash:    deriveAuthenticator(password, salt, scryptN, scryptR, scryptP),
	}
}

// deriveAuthenticator runs the memory-hard KDF. The output is compared only
// through subtle.ConstantTimeCompare.
func deriveAuthenticator(password string, salt []byte, n, r, p int) []byte {
	key, err := scrypt.Key([]byte(password), salt, n, r, p, keyLen)
	if err != nil {
		panic("remote credentials: scrypt unavailable: " + err.Error())
	}
	return key
}

// Verify reports whether password matches this record. Disabled records and
// unknown shapes never verify, and the comparison is constant time.
func (r CredentialRecord) Verify(password string) bool {
	if !r.Enabled || r.User == "" || len(r.Salt) == 0 || len(r.Hash) == 0 || r.N < 16384 || r.R < 8 || r.P < 1 {
		return false
	}
	want := deriveAuthenticator(password, r.Salt, r.N, r.R, r.P)
	return subtle.ConstantTimeCompare(want, r.Hash) == 1
}

// credentialFile is the on-disk shape of --remote-basic-file.
type credentialFile struct {
	Format int                `json:"format"`
	Users  []CredentialRecord `json:"users"`
}

// WriteCredentialFile writes an operator-provisioned credential database
// with user-only permissions. Duplicate identities are refused: the file is
// a policy, not a log.
func WriteCredentialFile(path string, records []CredentialRecord) error {
	seen := make(map[string]bool, len(records))
	for _, rec := range records {
		if rec.User == "" {
			return fmt.Errorf("%w: empty user name", ErrBadCredentialFile)
		}
		if seen[rec.User] {
			return fmt.Errorf("%w: duplicate user %q", ErrBadCredentialFile, rec.User)
		}
		seen[rec.User] = true
	}
	data, err := json.MarshalIndent(credentialFile{Format: credentialFileFormat, Users: records}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// CredentialStore is the verified view of one credential file.
type CredentialStore struct {
	byUser map[string]CredentialRecord
}

// NewCredentialStore builds an in-memory store from provisioned records;
// tests and future non-file provisioning paths use it.
func NewCredentialStore(records []CredentialRecord) *CredentialStore {
	store := &CredentialStore{byUser: make(map[string]CredentialRecord, len(records))}
	for _, rec := range records {
		store.byUser[rec.User] = rec
	}
	return store
}

// LoadCredentialStore reads and validates an operator-provisioned file.
func LoadCredentialStore(path string) (*CredentialStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file credentialFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrBadCredentialFile, path, err)
	}
	if file.Format != credentialFileFormat {
		return nil, fmt.Errorf("%w: %s: format %d, want %d", ErrBadCredentialFile, path, file.Format, credentialFileFormat)
	}
	if len(file.Users) == 0 {
		return nil, fmt.Errorf("%w: %s: no users", ErrBadCredentialFile, path)
	}
	store := &CredentialStore{byUser: make(map[string]CredentialRecord, len(file.Users))}
	for _, rec := range file.Users {
		if rec.User == "" {
			return nil, fmt.Errorf("%w: %s: empty user name", ErrBadCredentialFile, path)
		}
		if _, dup := store.byUser[rec.User]; dup {
			return nil, fmt.Errorf("%w: %s: duplicate user %q", ErrBadCredentialFile, path, rec.User)
		}
		store.byUser[rec.User] = rec
	}
	return store, nil
}

// Lookup returns the record for one user.
func (s *CredentialStore) Lookup(user string) (CredentialRecord, bool) {
	rec, ok := s.byUser[user]
	return rec, ok
}

// Verify reports whether user/password pair verifies. Unknown users verify
// nothing, and the same generic outcome covers every failure so the error
// channel never distinguishes them (§6).
func (s *CredentialStore) Verify(user, password string) bool {
	rec, ok := s.byUser[user]
	if !ok {
		return false
	}
	return rec.Verify(password)
}

// throttleMaxSources bounds the failure table: an attacker inventing users
// and sources cannot grow daemon memory without limit (§6 finite limits).
const throttleMaxSources = 4096

// throttleKey identifies one (user, source) pair.
type throttleKey struct {
	user   string
	source string
}

// ThrottledVerifier wraps a CredentialStore with per-user/source throttling.
// Repeated failures deny even the correct password for the window, with the
// same generic outcome as any other failure.
type ThrottledVerifier struct {
	store       *CredentialStore
	window      time.Duration
	maxFailures int

	mu       sync.Mutex
	failures map[throttleKey]*throttleState
}

type throttleState struct {
	count       int
	lockedUntil time.Time
	last        time.Time // last failure, for bounded-table eviction
}

// NewThrottledVerifier builds the throttling wrapper; maxFailures failures
// from one (user, source) pair lock it out for window.
func NewThrottledVerifier(store *CredentialStore, maxFailures int, window time.Duration) *ThrottledVerifier {
	return &ThrottledVerifier{
		store:       store,
		window:      window,
		maxFailures: maxFailures,
		failures:    make(map[throttleKey]*throttleState),
	}
}

// Verify reports whether the credential is accepted right now. source is the
// remote address the attempt came from; failures are counted per user and
// source so one attacker cannot lock out another.
func (v *ThrottledVerifier) Verify(user, password, source string) bool {
	if user == "" || source == "" {
		return false
	}
	key := throttleKey{user: user, source: source}
	now := time.Now()
	v.mu.Lock()
	st, tracked := v.failures[key]
	if tracked && now.Before(st.lockedUntil) {
		v.mu.Unlock()
		return false
	}
	v.mu.Unlock()

	ok := v.store.Verify(user, password)

	v.mu.Lock()
	defer v.mu.Unlock()
	if ok {
		delete(v.failures, key)
		return true
	}
	st, tracked = v.failures[key]
	if !tracked {
		// Bound the table: make room before adding a new source, so an
		// invented-user flood costs bounded memory (§6 finite limits).
		if len(v.failures) >= throttleMaxSources {
			v.evictOldest(now)
		}
		st = &throttleState{}
		v.failures[key] = st
	}
	st.count++
	st.last = now
	if st.count >= v.maxFailures {
		st.lockedUntil = now.Add(v.window)
		st.count = 0
	}
	return false
}

// Throttled reports whether the pair is currently locked out. Callers use it
// to log a generic refusal without re-running the KDF.
func (v *ThrottledVerifier) Throttled(user, source string) bool {
	key := throttleKey{user: user, source: source}
	v.mu.Lock()
	defer v.mu.Unlock()
	st, tracked := v.failures[key]
	return tracked && time.Now().Before(st.lockedUntil)
}

// evictOldest drops the least-recently-failed entry to make room; it assumes
// the mutex is held. Under a flood the oldest counter resets — the throttle
// stays correct for every source that is still being tracked, and memory
// stays bounded, which is the hard requirement.
func (v *ThrottledVerifier) evictOldest(now time.Time) {
	var oldestKey throttleKey
	var oldest time.Time
	first := true
	for key, st := range v.failures {
		if first || st.last.Before(oldest) {
			oldestKey, oldest, first = key, st.last, false
		}
	}
	if !first {
		delete(v.failures, oldestKey)
	}
}

// BasicCredentials splits an RFC 7617 Authorization header value. The only
// accepted scheme is Basic with user:password; anything else is refused
// before any KDF work happens.
func BasicCredentials(header string) (user, password string, ok bool) {
	const scheme = "basic "
	if len(header) < len(scheme) || !strings.EqualFold(header[:len(scheme)], scheme) {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len(scheme):]))
	if err != nil {
		return "", "", false
	}
	user, password, found := strings.Cut(string(raw), ":")
	if !found {
		return "", "", false
	}
	return user, password, true
}

// basicAuthorizationHeader renders the RFC 7617 Authorization value. It
// lives here so the client dialer and the tests share one definition.
func basicAuthorizationHeader(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}
