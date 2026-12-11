package staff

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Argon2id with OWASP's settings: 19 MiB, 2 passes, 1 thread.
const (
	argonTime = 2
	saltSize  = 16
	keySize   = 32

	minPassword = 10  // characters
	maxPassword = 256 // bytes
)

// argonMemory is in KiB. Only this package's tests lower it, to be quick.
var argonMemory uint32 = 19 * 1024

func hashPrefix() string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=1$", argon2.Version, argonMemory, argonTime)
}

// hashing bounds how many hashes run at once, so that many sign-ins cannot
// use up the machine's memory.
var hashing = make(chan struct{}, 2)

func derive(ctx context.Context, password string, salt []byte) ([]byte, error) {
	select {
	case hashing <- struct{}{}:
		defer func() { <-hashing }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return argon2.IDKey([]byte(password), salt, argonTime, argonMemory, 1, keySize), nil
}

func checkPassword(p string) error {
	if utf8.RuneCountInString(p) < minPassword || len(p) > maxPassword {
		return fmt.Errorf("%w: the password needs at least %d characters", ErrInvalid, minPassword)
	}
	return nil
}

func hashPassword(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltSize)
	rand.Read(salt)
	key, err := derive(ctx, password, salt)
	if err != nil {
		return "", err
	}
	b := base64.RawStdEncoding
	return hashPrefix() + b.EncodeToString(salt) + "$" + b.EncodeToString(key), nil
}

// parseHash accepts only our own settings: a hash from elsewhere could ask for
// gigabytes of memory.
func parseHash(h string) (salt, key []byte, ok bool) {
	rest, ok := strings.CutPrefix(h, hashPrefix())
	if !ok {
		return nil, nil, false
	}
	a, b, ok := strings.Cut(rest, "$")
	if !ok {
		return nil, nil, false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(a)
	key, err2 := base64.RawStdEncoding.DecodeString(b)
	return salt, key, err1 == nil && err2 == nil && len(salt) == saltSize && len(key) == keySize
}

// verifyPassword takes the same time when there is no such account (an empty
// hash), so the answer's delay does not say which accounts exist.
func verifyPassword(ctx context.Context, password, hash string) (bool, error) {
	salt, want, ok := parseHash(hash)
	if !ok {
		salt, want = make([]byte, saltSize), make([]byte, keySize)
	}
	got, err := derive(ctx, password, salt)
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1 && ok, nil
}
