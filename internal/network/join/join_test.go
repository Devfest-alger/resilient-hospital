package join

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/invite"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// Invented keys, from public labels. Never use them outside tests.
func key(label string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test join " + label))
	return ed25519.NewKeyFromSeed(s[:])
}

func sealing(t *testing.T, name string) []byte {
	seed := sha256.Sum256([]byte("test join seal " + name))
	k, err := envelope.KEM().DeriveKeyPair(seed[:])
	if err != nil {
		t.Fatal(err)
	}
	return k.PublicKey().Bytes()
}

func ca(name string) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "NEBULA CERTIFICATE V2", Bytes: []byte(name)}))
}

func member(t *testing.T, name string, n byte) directory.Member {
	return directory.Member{Name: name, Type: "hospital",
		Address:    netip.AddrFrom4([4]byte{10, 42, n, 1}),
		Range:      netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 42, n, 0}), 24),
		SigningKey: key(name).Public().(ed25519.PublicKey), SealingKey: sealing(t, name), NebulaCA: ca(name)}
}

// trusted is A, B and C under the majority rule.
func trusted(t *testing.T) *directory.List {
	t.Helper()
	c := directory.Content{Version: 1, Founders: []string{"A", "B", "C"}, Rule: directory.Majority}
	for i, n := range []string{"A", "B", "C"} {
		c.Members = append(c.Members, member(t, n, byte(i+1)))
	}
	raw, err := directory.New(c)
	for _, s := range []string{"A", "B"} {
		if err == nil {
			raw, err = directory.Sign(raw, s, key(s))
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	fp, _ := directory.Fingerprint(raw)
	l, err := directory.Found(raw, fp)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

type rig struct {
	t        *testing.T
	door     *Door
	book     *invite.Book
	base     *directory.List
	proposed [][]byte
	audit    []string
	mu       sync.Mutex
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	book, err := invite.Open(filepath.Join(dir, "invitations.db"), "A", key("A"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { book.Close() })
	door, err := Open(filepath.Join(dir, "joins.db"), "A", book)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { door.Close() })
	r := &rig{t: t, door: door, book: book, base: trusted(t)}
	door.Base = func(context.Context) (*directory.List, error) { r.mu.Lock(); defer r.mu.Unlock(); return r.base, nil }
	// The agreement, as every hospital runs it: the entry must follow the
	// trusted list.
	door.Propose = func(_ context.Context, entry []byte) (uint64, rules.Decision, error) {
		r.proposed = append(r.proposed, entry)
		file, _ := strings.CutPrefix(string(entry), rules.ListPrefix)
		if _, err := r.base.Update([]byte(file)); err != nil {
			return 7, rules.Decision{Answer: rules.Rejected, Reason: err.Error()}, nil
		}
		return 7, rules.Decision{Answer: rules.Accepted}, nil
	}
	door.Audit = func(_ context.Context, action, decision, reason string) error {
		r.audit = append(r.audit, action+" "+decision+" "+reason)
		return nil
	}
	return r
}

// request is what "hospital join" sends for D: public parts only.
func (r *rig) request(name, code string) []byte {
	body, _ := json.Marshal(Request{Code: code, Name: name, Address: "10.42.4.1", Range: "10.42.4.0/24", NebulaCA: ca(name),
		SigningKey: base64.StdEncoding.EncodeToString(key(name).Public().(ed25519.PublicKey)),
		SealingKey: base64.StdEncoding.EncodeToString(sealing(r.t, name))})
	return body
}

func (r *rig) invite(name string) string {
	code, _, err := r.book.Make(r.t.Context(), name, time.Now())
	if err != nil {
		r.t.Fatal(err)
	}
	return code
}

// approve is what an approving hospital's gateway does.
func (r *rig) approve(w Waiting, by string) (Waiting, error) {
	r.t.Helper()
	if _, err := Check(r.base, w.Draft); err != nil {
		r.t.Fatalf("%s: %v", by, err)
	}
	sig, err := directory.Signature(w.Draft, key(by))
	if err != nil {
		r.t.Fatal(err)
	}
	return r.door.Sign(r.t.Context(), w.ID, by, sig)
}

// #181: D's request needs 2 of A, B and C; 1 of 3 is not enough, and D's own
// signature never counts.
func TestDJoinsWithTwoApprovals(t *testing.T) {
	r := newRig(t)
	w, err := r.door.Ask(t.Context(), r.request("D", r.invite("D")))
	if err != nil {
		t.Fatal(err)
	}
	if w.State != Pending || w.Need != 2 || len(w.SignedBy) != 0 || w.Address != "10.42.4.1" {
		t.Fatalf("%+v", w)
	}
	if w, err = r.approve(w, "B"); err != nil || w.State != Pending || len(r.proposed) != 0 {
		t.Fatalf("1 of 3: %+v %v", w, err)
	}
	sigD, _ := directory.Signature(w.Draft, key("D"))
	if _, err := r.door.Sign(t.Context(), w.ID, "D", sigD); !errors.Is(err, ErrNotYours) {
		t.Fatalf("D signing its own admission: %v", err)
	}
	// A signature claimed for C, made with B's key: the signer comes from
	// the caller, and the key must be C's.
	sigB, _ := directory.Signature(w.Draft, key("B"))
	if _, err := r.door.Sign(t.Context(), w.ID, "C", sigB); !errors.Is(err, ErrNotYours) {
		t.Fatalf("B's signature as C: %v", err)
	}
	if w, err = r.approve(w, "C"); err != nil || w.State != Proposed || w.Answer != rules.Accepted || len(r.proposed) != 1 {
		t.Fatalf("2 of 3: %+v %v", w, err)
	}
	// Once agreed, the trusted list includes D: the request still shows
	// what was counted when it was proposed.
	file, _ := strings.CutPrefix(string(r.proposed[0]), rules.ListPrefix)
	next, err := r.base.Update([]byte(file))
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	old := r.base
	r.base = next
	r.mu.Unlock()
	if got, _ := r.door.Get(t.Context(), w.ID); got.Need != 2 || strings.Join(got.SignedBy, ",") != "B,C" || strings.Join(got.Signers, ",") != "A,B,C" {
		t.Fatalf("after agreement: %+v", got)
	}
	r.mu.Lock()
	r.base = old
	r.mu.Unlock()
	if _, err := r.approve(w, "A"); !errors.Is(err, ErrClosed) {
		t.Fatalf("after the proposal: %v", err)
	}
	t.Logf("audit:\n%s", strings.Join(r.audit, "\n"))
}

// The invitation is checked: another name, a used code, a forged one.
func TestTheDoorChecksTheInvitation(t *testing.T) {
	r := newRig(t)
	code := r.invite("D")
	if _, err := r.door.Ask(t.Context(), r.request("E", code)); !errors.Is(err, invite.ErrName) {
		t.Fatalf("another name: %v", err)
	}
	if _, err := r.door.Ask(t.Context(), r.request("D", code)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.door.Ask(t.Context(), r.request("D", code)); !errors.Is(err, invite.ErrUsed) {
		t.Fatalf("used twice: %v", err)
	}
	if _, err := r.door.Ask(t.Context(), r.request("D", "AAAA")); !errors.Is(err, invite.ErrMalformed) {
		t.Fatalf("no code: %v", err)
	}
	// A bad member does not use up the invitation.
	code = r.invite("F")
	bad := strings.Replace(string(r.request("F", code)), "10.42.4.1", "10.42.1.1", 1) // A's address
	if _, err := r.door.Ask(t.Context(), []byte(bad)); !errors.Is(err, ErrRequest) {
		t.Fatalf("a taken address: %v", err)
	}
	if _, err := r.door.Ask(t.Context(), r.request("F", code)); err != nil {
		t.Fatalf("the code after a bad request: %v", err)
	}
}

// Only public parts: an extra field, such as a private key, is refused, as are
// oversized requests; and the door reads only so many a minute.
func TestTheDoorRefusesMore(t *testing.T) {
	r := newRig(t)
	now := time.Now()
	r.door.Now = func() time.Time { return now }
	withKey := strings.Replace(string(r.request("D", r.invite("D"))), `"code"`, `"private_key":"x","code"`, 1)
	for _, body := range []string{withKey, strings.Repeat(" ", MaxRequest+1), "{}{}", "not json"} {
		if _, err := r.door.Ask(t.Context(), []byte(body)); !errors.Is(err, ErrRequest) && !errors.Is(err, invite.ErrMalformed) {
			t.Errorf("%.30q: %v", body, err)
		}
	}
	for range PerMinute {
		r.door.Ask(t.Context(), []byte("x"))
	}
	if _, err := r.door.Ask(t.Context(), r.request("D", r.invite("D"))); !errors.Is(err, ErrBusy) {
		t.Fatalf("over the limit: %v", err)
	}
	now = now.Add(time.Minute)
	if _, err := r.door.Ask(t.Context(), r.request("D", r.invite("D"))); err != nil {
		t.Fatalf("a minute later: %v", err)
	}
}

// An approving hospital signs only the list it trusts plus one hospital.
func TestCheckRefusesAnyOtherChange(t *testing.T) {
	r := newRig(t)
	w, err := r.door.Ask(t.Context(), r.request("D", r.invite("D")))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := Check(r.base, w.Draft); err != nil || m.Name != "D" {
		t.Fatalf("the honest draft: %v", err)
	}
	change := func(f func(*directory.Content)) []byte {
		c := r.base.Content()
		c.Version++
		c.Members = append(c.Members, member(t, "D", 4))
		f(&c)
		raw, err := directory.New(c)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for what, raw := range map[string][]byte{
		"C's key replaced": change(func(c *directory.Content) { c.Members[2].SigningKey = key("X").Public().(ed25519.PublicKey) }),
		"two newcomers":    change(func(c *directory.Content) { c.Members = append(c.Members, member(t, "E", 5)) }),
		"two versions up":  change(func(c *directory.Content) { c.Version++ }),
		"rule dropped":     change(func(c *directory.Content) { c.Rule = "" }),
		"a laboratory":     change(func(c *directory.Content) { c.Members[3].Type = "lab" }),
	} {
		if _, err := Check(r.base, raw); !errors.Is(err, ErrDraft) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// If the trusted list moves on, a request's signatures can never count.
func TestARequestGoesStale(t *testing.T) {
	r := newRig(t)
	w, err := r.door.Ask(t.Context(), r.request("D", r.invite("D")))
	if err != nil {
		t.Fatal(err)
	}
	if w, err = r.approve(w, "B"); err != nil {
		t.Fatal(err)
	}
	c := r.base.Content()
	c.Version = 2
	raw, _ := directory.New(c)
	raw, _ = directory.Sign(raw, "A", key("A"))
	raw, _ = directory.Sign(raw, "C", key("C"))
	next, err := r.base.Update(raw)
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.base = next
	r.mu.Unlock()
	sig, _ := directory.Signature(w.Draft, key("C"))
	if w, err = r.door.Sign(t.Context(), w.ID, "C", sig); err != nil || w.State != Stale || len(r.proposed) != 0 {
		t.Fatalf("%+v %v", w, err)
	}
}

// The hospital whose door holds a request may refuse it: it is closed, and
// no signature can be added after.
func TestARefusedRequestIsClosed(t *testing.T) {
	r := newRig(t)
	w, err := r.door.Ask(t.Context(), r.request("D", r.invite("D")))
	if err != nil {
		t.Fatal(err)
	}
	if w, err = r.door.Refuse(t.Context(), w.ID, "admin-001"); err != nil || w.State != Refused {
		t.Fatalf("%+v %v", w, err)
	}
	sig, _ := directory.Signature(w.Draft, key("B"))
	if _, err := r.door.Sign(t.Context(), w.ID, "B", sig); !errors.Is(err, ErrClosed) {
		t.Fatalf("signed after a refusal: %v", err)
	}
	if _, err := r.door.Refuse(t.Context(), w.ID, "admin-001"); !errors.Is(err, ErrClosed) {
		t.Fatalf("refused twice: %v", err)
	}
	if !strings.Contains(r.audit[len(r.audit)-1], "join_refuse allowed join of D refused at A by admin-001") {
		t.Fatalf("audit: %v", r.audit)
	}
}
