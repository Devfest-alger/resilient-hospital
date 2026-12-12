// Package shared keeps a patient's shared file: the entries a hospital chose
// to share with other hospitals (issue #41).
//
// A file is a random number. Its entries are agreed by every hospital (#39)
// and decided by the same rules (#40), but only the hospitals with access can
// read them: each entry has its own key, locked for each of them (#11). The
// stored entries are the sealed bytes, nothing else, so a copy of the
// database tells a hospital without access who wrote what and when, never
// what.
//
// When a hospital opens a file, its first entry gives access to its backup
// hospital, so the file survives the hospital's loss. An access_grant carries
// the keys of the entries written before it, so a hospital given access later
// reads the whole file.
package shared

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/agree"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// Types a person may share. The access types are written by Open and Grant.
var Shareable = []string{"summary", "lab", "imaging", "care_event", "transfer", "remark"}

var (
	ErrNoFile   = errors.New("no shared file")
	ErrNoAccess = errors.New("this hospital has no access to the file")
	ErrInvalid  = errors.New("invalid")
)

// Ledger is the agreed list of entries: the agreement between hospitals.
type Ledger interface {
	Propose(ctx context.Context, entry []byte) (uint64, error)
	Entries(ctx context.Context, after uint64, limit int) ([]agree.Entry, error)
	Decision(ctx context.Context, position uint64) (rules.Decision, error)
}

// Members is the signed list of hospitals.
type Members interface {
	envelope.Directory
	SealingKey(name string) (hpke.PublicKey, bool)
	Hospitals() []string
}

// Keys are this hospital's own. They never leave it.
type Keys struct {
	Hospital string
	Signing  ed25519.PrivateKey
	Sealing  hpke.PrivateKey
	// NIN is the key of the NIN code, the same in every hospital. Without it,
	// the code of a NIN cannot be computed, so it cannot be guessed from the
	// headers every hospital sees.
	NIN []byte
}

// Files is this hospital's view of the shared files.
type Files struct {
	keys    Keys
	ledger  Ledger
	members func() (Members, error)
	db      *sql.DB // the node's: the queue, and which file is whose
	now     func() time.Time

	sending   sync.Mutex // one sender at a time, so the order holds
	behind    bool       // the last try failed: a return is a new round
	round     Round
	confirmed atomic.Int64 // when the others were last heard, Unix seconds
}

// New needs the node's database, opened by store.Open.
func New(keys Keys, ledger Ledger, members func() (Members, error), db *sql.DB) (*Files, error) {
	if keys.Hospital == "" || len(keys.Signing) != ed25519.PrivateKeySize || keys.Sealing == nil {
		return nil, errors.New("shared: this hospital's keys are missing")
	}
	if len(keys.NIN) < 32 {
		return nil, errors.New("shared: the NIN key must be at least 32 bytes")
	}
	return &Files{keys: keys, ledger: ledger, members: members, db: db, now: time.Now}, nil
}

// Patient is who a file is about, inside the opening entry.
type Patient struct {
	NameFR    string `cbor:"name_fr,omitempty" json:"name_fr,omitempty"`
	NameAR    string `cbor:"name_ar,omitempty" json:"name_ar,omitempty"`
	Sex       string `cbor:"sex,omitempty" json:"sex,omitempty"`
	BirthDate string `cbor:"birth_date,omitempty" json:"birth_date,omitempty"`
	BirthYear int    `cbor:"birth_year,omitempty" json:"birth_year,omitempty"`
}

// content is what an entry locks.
type content struct {
	Patient *Patient          `cbor:"patient,omitempty"`
	Text    string            `cbor:"text,omitempty"`
	Details any               `cbor:"details,omitempty"`
	Keys    map[string][]byte `cbor:"keys,omitempty"` // access_grant: earlier entries' keys
}

// Backup is the hospital that also holds a hospital's files: the one before
// it in the signed list, so with A, B and C, C holds A's.
func Backup(m Members, hospital string) (string, bool) {
	all := m.Hospitals()
	i := slices.Index(all, hospital)
	if i < 0 || len(all) < 2 {
		return "", false
	}
	return all[(i+len(all)-1)%len(all)], true
}

// NINCode is the keyed hash of a NIN, the same in every hospital.
func (f *Files) NINCode(nin string) []byte {
	m := hmac.New(sha256.New, f.keys.NIN)
	m.Write([]byte("hospital nin code v1\x00" + strings.TrimSpace(nin)))
	return m.Sum(nil)[:16]
}

// Result is where an entry was agreed, and the answer.
type Result struct {
	EntryID  string `json:"entry_id"`
	Position uint64 `json:"position"`
	rules.Decision
}

// Open starts a shared file for a patient. Its first entry gives access to
// the backup hospital and holds who the patient is.
func (f *Files) Open(ctx context.Context, author string, p Patient, nin string) (string, Result, error) {
	m, err := f.members()
	if err != nil {
		return "", Result{}, err
	}
	backup, ok := Backup(m, f.keys.Hospital)
	if !ok {
		return "", Result{}, errors.New("shared: no backup hospital in the signed list")
	}
	file := envelope.NewFileID()
	h := f.header(file, "access_grant", author, nil)
	if nin != "" {
		h.NINCode = f.NINCode(nin)
	}
	r, err := f.propose(ctx, m, h, content{Patient: &p}, []string{f.keys.Hospital, backup})
	return file, r, err
}

// Share adds an entry to a file, locked for every hospital with access.
func (f *Files) Share(ctx context.Context, file, author, typ, text string, details any, replaces []string) (Result, error) {
	if !slices.Contains(Shareable, typ) {
		return Result{}, fmt.Errorf("%w: cannot share an entry of type %q", ErrInvalid, typ)
	}
	m, err := f.members()
	if err != nil {
		return Result{}, err
	}
	all, err := f.entries(ctx, m, file)
	if err != nil {
		return Result{}, err
	}
	access := accessOf(all)
	if !slices.Contains(access, f.keys.Hospital) {
		return Result{}, ErrNoAccess
	}
	if typ == "summary" && replaces == nil {
		replaces = latestSummaries(all)
	}
	return f.propose(ctx, m, f.header(file, typ, author, replaces), content{Text: text, Details: details}, access)
}

// Grant gives a hospital access to a file, with the keys of every entry this
// hospital can read, so it reads the whole file.
func (f *Files) Grant(ctx context.Context, file, author, to string) (Result, error) {
	m, err := f.members()
	if err != nil {
		return Result{}, err
	}
	if !slices.Contains(m.Hospitals(), to) {
		return Result{}, fmt.Errorf("%w: %s is not a hospital of the signed list", ErrInvalid, to)
	}
	all, err := f.entries(ctx, m, file)
	if err != nil {
		return Result{}, err
	}
	if !slices.Contains(accessOf(all), f.keys.Hospital) {
		return Result{}, ErrNoAccess
	}
	keys := map[string][]byte{}
	for _, e := range all {
		if e.key != nil {
			keys[e.EntryID] = e.key[:]
		}
	}
	return f.propose(ctx, m, f.header(file, "access_grant", author, nil), content{Keys: keys}, []string{f.keys.Hospital, to})
}

func (f *Files) header(file, typ, author string, replaces []string) envelope.Header {
	return envelope.Header{Version: envelope.Version, EntryID: "e-" + strings.TrimPrefix(envelope.NewFileID(), "f-"),
		FileID: file, Type: typ, Hospital: f.keys.Hospital, Author: author, CreatedAt: f.now().Unix(), Replaces: replaces}
}

func (f *Files) propose(ctx context.Context, m Members, h envelope.Header, c content, to []string) (Result, error) {
	raw, err := cbor.Marshal(c)
	if err != nil {
		return Result{}, err
	}
	receivers := map[string]hpke.PublicKey{}
	for _, name := range to {
		k, ok := m.SealingKey(name)
		if !ok {
			return Result{}, fmt.Errorf("shared: no sealing key for %s in the signed list", name)
		}
		receivers[name] = k
	}
	sealed, err := envelope.Seal(h, raw, receivers, f.keys.Signing)
	if err != nil {
		return Result{}, err
	}
	return f.queue(ctx, h.EntryID, h.FileID, sealed)
}

// Entry is one entry of a file, as this hospital sees it.
type Entry struct {
	Position  uint64   `json:"position"`
	EntryID   string   `json:"entry_id"`
	Type      string   `json:"type"`
	Hospital  string   `json:"hospital"`
	Author    string   `json:"author"`
	CreatedAt int64    `json:"created_at"`
	Version   int      `json:"version"` // 1, then one more for each correction
	Replaces  []string `json:"replaces,omitempty"`
	Receivers []string `json:"receivers"`
	rules.Decision
	// Label is what a person is told: agreed, waiting, to_check or rejected.
	Label string `json:"label"`
	// State: current, or replaced by a later version; disputed while a
	// summary is not settled. Empty for a rejected or waiting entry.
	State string `json:"state,omitempty"`
	// Readable is false for an entry this hospital has no key for.
	Readable bool     `json:"readable"`
	Patient  *Patient `json:"patient,omitempty"`
	Text     string   `json:"text,omitempty"`
	Details  any      `json:"details,omitempty"`

	key *envelope.EntryKey
}

// Read returns the entries of a file, in the agreed order, opened when this
// hospital can.
func (f *Files) Read(ctx context.Context, file string) ([]Entry, error) {
	m, err := f.members()
	if err != nil {
		return nil, err
	}
	all, err := f.entries(ctx, m, file)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, ErrNoFile
	}
	if !slices.Contains(accessOf(all), f.keys.Hospital) {
		return nil, ErrNoAccess
	}
	return all, nil
}

// Settle ends a dispute: a summary that replaces the current summary and
// every disputed one. The doctor writes it; both old versions stay readable.
func (f *Files) Settle(ctx context.Context, file, author, text string, details any) (Result, error) {
	all, err := f.Read(ctx, file)
	if err != nil {
		return Result{}, err
	}
	var replaces []string
	for _, e := range all {
		if e.Type == "summary" && (e.State == "current" || e.State == "disputed") {
			replaces = append(replaces, e.EntryID)
		}
	}
	if !slices.ContainsFunc(all, func(e Entry) bool { return e.Type == "summary" && e.State == "disputed" }) {
		return Result{}, fmt.Errorf("%w: nothing to settle in this file", ErrInvalid)
	}
	// A summary still waiting may be a settle: a second one would make two
	// summaries current.
	if slices.ContainsFunc(all, func(e Entry) bool { return e.Type == "summary" && e.Label == Waiting }) {
		return Result{}, fmt.Errorf("%w: a summary of this file is still waiting to be agreed", ErrInvalid)
	}
	return f.Share(ctx, file, author, "summary", text, details, replaces)
}

// Allergy is one allergy, and the version it comes from.
type Allergy struct {
	Name     string `json:"name"`
	EntryID  string `json:"entry_id"`
	Hospital string `json:"hospital"`
	Disputed bool   `json:"disputed"`
}

// Allergies are those of the current summary and, while it is disputed, of
// every disputed version too: no allergy is hidden by a dispute.
func Allergies(all []Entry) []Allergy {
	out := []Allergy{}
	for _, e := range all {
		if e.Type != "summary" || (e.State != "current" && e.State != "disputed") {
			continue
		}
		d, _ := e.Details.(map[any]any)
		list, _ := d["allergies"].([]any)
		for _, a := range list {
			if name, ok := a.(string); ok {
				out = append(out, Allergy{name, e.EntryID, e.Hospital, e.State == "disputed"})
			}
		}
	}
	return out
}

// refusedOpening reports whether this hospital opened file and the others
// refused that opening, so the file exists for nobody.
func (f *Files) refusedOpening(ctx context.Context, file string) bool {
	m, err := f.members()
	if err != nil {
		return false
	}
	all, err := f.entries(ctx, m, file)
	if err != nil || len(all) == 0 {
		return false
	}
	return all[0].Hospital == f.keys.Hospital && all[0].Answer == rules.Rejected && accessOf(all) == nil
}

// Find gives the file of a NIN, if a hospital opened one with it.
func (f *Files) Find(ctx context.Context, nin string) (string, error) {
	code := f.NINCode(nin)
	found := ""
	err := f.scan(ctx, func(e agree.Entry, h envelope.Header) {
		if found == "" && e.Answer == rules.Accepted && hmac.Equal(h.NINCode, code) {
			found = h.FileID
		}
	})
	if err == nil && found == "" {
		err = ErrNoFile
	}
	return found, err
}

// scan goes through every agreed entry whose signature holds.
func (f *Files) scan(ctx context.Context, each func(agree.Entry, envelope.Header)) error {
	m, err := f.members()
	if err != nil {
		return err
	}
	for after := uint64(0); ; {
		page, err := f.ledger.Entries(ctx, after, 500)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, e := range page {
			after = e.Position
			// The exact bytes agreed, checked again before anything is read.
			v, err := envelope.Verify(e.Bytes, m)
			if err != nil {
				continue
			}
			each(e, v.Header())
		}
	}
}

// entries reads one file. A grant this hospital can open gives it the keys
// of entries written before it, so grants are opened first.
func (f *Files) entries(ctx context.Context, m Members, file string) ([]Entry, error) {
	now := f.now()
	type agreed struct {
		a agree.Entry
		v *envelope.Entry
	}
	var found []agreed
	err := f.scan(ctx, func(a agree.Entry, h envelope.Header) {
		if h.FileID == file {
			v, _ := envelope.Verify(a.Bytes, m) // scan checked it
			found = append(found, agreed{a, v})
		}
	})
	if err != nil {
		return nil, err
	}
	// Then this hospital's own entries still waiting: it reads them, and
	// seals the next ones for the access they will give.
	queued, err := f.waiting(ctx, file)
	if err != nil {
		return nil, err
	}
	for _, a := range queued {
		v, err := envelope.Verify(a.Bytes, m)
		// Agreed but not marked sent yet (or a crash between the two): the
		// agreed one is already listed, and wins.
		if err != nil || slices.ContainsFunc(found, func(x agreed) bool { return x.v.Header().EntryID == v.Header().EntryID }) {
			continue
		}
		found = append(found, agreed{a, v})
	}
	open := func(v *envelope.Entry, keys map[string]envelope.EntryKey) (content, *envelope.EntryKey, bool) {
		raw, key, err := v.Open(f.keys.Hospital, f.keys.Sealing, now)
		if errors.Is(err, envelope.ErrNotReceiver) {
			k, ok := keys[v.Header().EntryID]
			if !ok {
				return content{}, nil, false
			}
			key = k
			raw, err = v.OpenWithKey(k, now)
		}
		var c content
		if err != nil || cbor.Unmarshal(raw, &c) != nil {
			return content{}, nil, false
		}
		return c, &key, true
	}
	keys := map[string]envelope.EntryKey{}
	for _, x := range found {
		// Only an accepted grant gives keys.
		if x.v.Header().Type != "access_grant" || x.a.Answer != rules.Accepted {
			continue
		}
		if c, _, ok := open(x.v, nil); ok {
			for id, k := range c.Keys {
				if len(k) == len(envelope.EntryKey{}) {
					keys[id] = envelope.EntryKey(k)
				}
			}
		}
	}
	var out []Entry
	versions := map[string]int{}
	for _, x := range found {
		h := x.v.Header()
		e := Entry{Position: x.a.Position, EntryID: h.EntryID, Type: h.Type, Hospital: h.Hospital, Author: h.Author,
			CreatedAt: h.CreatedAt, Replaces: h.Replaces, Receivers: x.v.Receivers(), Decision: x.a.Decision, Version: 1}
		for _, r := range h.Replaces {
			e.Version = max(e.Version, versions[r]+1)
		}
		if e.Answer != rules.Rejected {
			versions[h.EntryID] = e.Version
		}
		if c, key, ok := open(x.v, keys); ok {
			e.Readable, e.key = true, key
			e.Patient, e.Text, e.Details = c.Patient, c.Text, c.Details
		}
		out = append(out, e)
	}
	label(out)
	return out, nil
}

// latestSummaries is what a new summary replaces when the person names
// nothing: the summaries this hospital sees as latest, its own waiting ones
// included, never a disputed one: only Settle ends a dispute. Two hospitals
// that start from the same version make a dispute.
func latestSummaries(all []Entry) []string {
	replaced := map[string]bool{}
	for _, e := range all {
		if e.Answer == rules.Accepted || e.Answer == Waiting {
			for _, r := range e.Replaces {
				replaced[r] = true
			}
		}
	}
	var out []string
	for _, e := range all {
		if e.Type == "summary" && (e.State == "current" || e.Label == Waiting) && !replaced[e.EntryID] {
			out = append(out, e.EntryID)
		}
	}
	return out
}

// label tells each entry's label and state, from the answers.
func label(all []Entry) {
	replaced := map[string]bool{}
	for _, e := range all {
		if e.Answer == rules.Accepted {
			for _, r := range e.Replaces {
				replaced[r] = true
			}
		}
	}
	for i := range all {
		e := &all[i]
		switch e.Answer {
		case rules.Accepted:
			e.Label, e.State = "agreed", "current"
		case rules.Disputed:
			e.Label, e.State = "to_check", "disputed"
		case Waiting:
			e.Label = Waiting
		default:
			e.Label = "rejected"
		}
		if e.State != "" && replaced[e.EntryID] {
			e.State = "replaced"
		}
	}
}

// accessOf lists the hospitals with access, as the rules (#40) give it: the
// hospital that opened the file, and the receivers of each accepted grant.
// This hospital's own waiting entries count too, as they will once agreed.
func accessOf(all []Entry) []string {
	var access []string
	for _, e := range all {
		if e.Answer != rules.Accepted && e.Answer != Waiting {
			continue
		}
		if len(access) == 0 {
			access = append(access, e.Hospital)
		}
		if e.Type == "access_grant" {
			access = append(access, e.Receivers...)
		}
	}
	slices.Sort(access)
	return slices.Compact(access)
}
