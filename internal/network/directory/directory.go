// Package directory is the signed list of members: who takes part, with which
// keys. It is the only source of a member's keys and type.
//
// A file is the list's bytes plus signatures over exactly those bytes. A node
// trusts a first list because a person checked its fingerprint, and a later
// one only if enough hospitals of the list it already trusts signed it. How
// many is the trusted list's rule:
//   - "majority": more than half of its hospitals (2 of 3, 3 of 4, 3 of 5).
//     A newcomer never signs its own admission: it is not in the trusted list.
//   - no rule (the first lists): two of the three founders.
//
// Keys inside a new file never vouch for that file.
//
// A hospital whose keys the new file changes cannot sign it: every signature
// must check against the signer's keys in both lists. So the others replace
// its key, and every accepted file can still be checked against its own keys.
package directory

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/fxamacker/cbor/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
)

const (
	maxFile    = 1 << 20
	maxMembers = 1024
	founders   = 3
	needed     = 2

	// Signatures made for the list never work for anything else.
	signContext = "resilient-hospital/directory/v1"
)

var (
	ErrMalformed   = errors.New("directory: malformed list")
	ErrSignatures  = errors.New("directory: needs the signatures of a majority of the hospitals (or of two founders, without the majority rule)")
	ErrVersion     = errors.New("directory: version is not newer")
	ErrFounders    = errors.New("directory: founding hospitals cannot change")
	ErrFingerprint = errors.New("directory: fingerprint does not match")
)

var (
	memberName  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,31}$`)
	memberTypes = []string{"hospital", "lab", "pharmacy", "clinic"}
)

// Majority is the rule that a majority of the trusted list's hospitals sign
// the next list.
const Majority = "majority"

// Member is one participant.
type Member struct {
	Name       string
	Type       string // hospital, lab, pharmacy or clinic
	Address    netip.Addr
	Range      netip.Prefix
	NebulaCA   string // PEM. Required for a hospital
	SigningKey []byte // Ed25519
	SealingKey []byte // X25519
}

// Content is what a list says.
type Content struct {
	Version  uint64
	Founders []string
	Members  []Member
	// Rule says who signs the next list: Majority, or "" for two founders.
	Rule string
}

// KeyChangeError warns that a refused file would have replaced keys.
type KeyChangeError struct{ Members []string }

func (e *KeyChangeError) Error() string {
	return fmt.Sprintf("WARNING: keys of %s would change without two valid founder signatures: %v",
		strings.Join(e.Members, ", "), ErrSignatures)
}

func (e *KeyChangeError) Unwrap() error { return ErrSignatures }

// List is a list that passed the checks. Only Found, Load and Update make one.
type List struct {
	content Content
	file    []byte
	signed  []byte
}

type wireFile struct {
	List       []byte            `cbor:"l"`
	Signatures map[string][]byte `cbor:"s"`
}

type wireList struct {
	Version  uint64       `cbor:"version"`
	Founders []string     `cbor:"founders"`
	Members  []wireMember `cbor:"members"`
	// Rule, empty in the first lists: their bytes are unchanged.
	Rule string `cbor:"rule,omitempty"`
}

type wireMember struct {
	Name       string `cbor:"name"`
	Type       string `cbor:"type"`
	Address    string `cbor:"address"`
	Range      string `cbor:"range"`
	NebulaCA   string `cbor:"nebula_ca"`
	SigningKey []byte `cbor:"signing_key"`
	SealingKey []byte `cbor:"sealing_key"`
}

var encMode, decMode = modes()

func modes() (cbor.EncMode, cbor.DecMode) {
	enc, err := cbor.CoreDetEncOptions().EncMode()
	if err != nil {
		panic(err)
	}
	dec, err := cbor.DecOptions{
		DupMapKey:         cbor.DupMapKeyEnforcedAPF,
		IndefLength:       cbor.IndefLengthForbidden,
		TagsMd:            cbor.TagsForbidden,
		ExtraReturnErrors: cbor.ExtraDecErrorUnknownField,
		FieldNameMatching: cbor.FieldNameMatchingCaseSensitive,
		MaxArrayElements:  maxMembers,
		MaxMapPairs:       16,
		MaxNestedLevels:   4,
	}.DecMode()
	if err != nil {
		panic(err)
	}
	return enc, dec
}

// New makes an unsigned file.
func New(c Content) ([]byte, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	w := wireList{Version: c.Version, Founders: c.Founders, Rule: c.Rule}
	for _, m := range c.Members {
		w.Members = append(w.Members, wireMember{m.Name, m.Type, m.Address.String(), m.Range.String(), m.NebulaCA, m.SigningKey, m.SealingKey})
	}
	list, err := encMode.Marshal(w)
	if err != nil {
		return nil, err
	}
	return encode(wireFile{list, map[string][]byte{}})
}

// Sign adds the signature of the hospital called name.
func Sign(raw []byte, name string, key ed25519.PrivateKey) ([]byte, error) {
	f, err := decodeFile(raw)
	if err != nil {
		return nil, err
	}
	if !memberName.MatchString(name) || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("directory: invalid signer")
	}
	if f.Signatures[name], err = key.Sign(nil, f.List, &ed25519.Options{Hash: crypto.Hash(0), Context: signContext}); err != nil {
		return nil, err
	}
	return encode(f)
}

// Signature is key's signature over the list in raw, to send to the hospital
// that collects them (#181). It checks nothing: read the list first.
func Signature(raw []byte, key ed25519.PrivateKey) ([]byte, error) {
	f, err := decodeFile(raw)
	if err != nil {
		return nil, err
	}
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("directory: invalid key")
	}
	return key.Sign(nil, f.List, &ed25519.Options{Hash: crypto.Hash(0), Context: signContext})
}

// Countersign adds name's signature to a file meant to follow l, only if it
// would count: name may sign after l, and the signature checks against name's
// key in both lists. Anything else is ErrSignatures, and nothing is added.
func (l *List) Countersign(raw []byte, name string, sig []byte) ([]byte, error) {
	f, err := decodeFile(raw)
	if err != nil {
		return nil, err
	}
	next, err := decodeList(f.List)
	if err != nil {
		return nil, err
	}
	who, _ := Signers(l.content)
	if !slices.Contains(who, name) || !verifies(l.content, name, f.List, sig) || !verifies(next, name, f.List, sig) {
		return nil, ErrSignatures
	}
	f.Signatures[name] = bytes.Clone(sig)
	return encode(f)
}

// Fingerprint identifies what a file says, whoever signed it. People compare it
// by phone or in person.
func Fingerprint(raw []byte) (string, error) {
	f, err := decodeFile(raw)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(f.List)
	return hex.EncodeToString(sum[:]), nil
}

// Inspect reads what a file says without trusting it, so that a person can read
// a list before signing it. signers are the names that claim to have signed.
func Inspect(raw []byte) (c Content, signers []string, err error) {
	f, err := decodeFile(raw)
	if err != nil {
		return Content{}, nil, err
	}
	if c, err = decodeList(f.List); err != nil {
		return Content{}, nil, err
	}
	return c, slices.Sorted(maps.Keys(f.Signatures)), nil
}

// Found accepts a first list, whose fingerprint a person has checked.
func Found(raw []byte, fingerprint string) (*List, error) {
	got, err := Fingerprint(raw)
	if err != nil {
		return nil, err
	}
	if got != strings.ToLower(strings.TrimSpace(fingerprint)) {
		return nil, ErrFingerprint
	}
	return Load(raw)
}

// Load reads the file a node accepted earlier. Never use it for a file that
// came from elsewhere: use Found or Update.
//
// It checks what a list can show alone: at least two signatures, each by a
// signer the list allows, valid under the list's own keys. It cannot check
// the full count: under the majority rule, a list that admits D was signed by
// a majority of the hospitals before D, fewer than a majority after (#187).
// Trust came from Update, or from a person checking the fingerprint.
func Load(raw []byte) (*List, error) {
	f, err := decodeFile(raw)
	if err != nil {
		return nil, err
	}
	c, err := decodeList(f.List)
	if err != nil {
		return nil, err
	}
	who, _ := Signers(c)
	if len(f.Signatures) < needed {
		return nil, ErrSignatures
	}
	for name, sig := range f.Signatures {
		if !slices.Contains(who, name) || !verifies(c, name, f.List, sig) {
			return nil, ErrSignatures
		}
	}
	return &List{c, bytes.Clone(raw), f.List}, nil
}

// Update returns the list after reading a new file. The same list again changes
// nothing.
func (l *List) Update(raw []byte) (*List, error) {
	f, err := decodeFile(raw)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(f.List, l.signed) {
		return l, nil
	}
	// Check against the keys already trusted, before reading what the file says.
	if err := checkSignatures(f, l.content); err != nil {
		return nil, l.explain(f.List, err)
	}
	next, err := decodeList(f.List)
	if err != nil {
		return nil, err
	}
	if !sameNames(next.Founders, l.content.Founders) {
		return nil, ErrFounders
	}
	if next.Version <= l.content.Version {
		return nil, ErrVersion
	}
	// The signers' keys must be the same in the new list.
	if err := sameSigners(f, next); err != nil {
		return nil, l.explain(f.List, err)
	}
	return &List{next, bytes.Clone(raw), f.List}, nil
}

// explain turns a refusal into a warning when the refused list replaces keys.
// What it reads is used for the message only, never trusted.
func (l *List) explain(list []byte, refusal error) error {
	next, err := decodeList(list)
	if err != nil {
		return refusal
	}
	if next.Version <= l.content.Version {
		return ErrVersion
	}
	if changed := KeyChanges(l, &List{content: next}); len(changed) > 0 {
		return &KeyChangeError{changed}
	}
	return refusal
}

// KeyChanges names the members of both lists whose keys differ.
func KeyChanges(old, next *List) []string {
	var changed []string
	for _, m := range next.content.Members {
		was, ok := old.Member(m.Name)
		if ok && (!bytes.Equal(was.SigningKey, m.SigningKey) || !bytes.Equal(was.SealingKey, m.SealingKey) || was.NebulaCA != m.NebulaCA) {
			changed = append(changed, m.Name)
		}
	}
	slices.Sort(changed)
	return changed
}

// Content returns a copy of what the list says, to draft the next one.
func (l *List) Content() Content {
	c := l.content
	c.Founders = slices.Clone(c.Founders)
	c.Members = make([]Member, len(l.content.Members))
	for i, m := range l.content.Members {
		c.Members[i] = m.clone()
	}
	return c
}

// Signed lists who validly signed a file meant to follow l, and how many
// must: a signature counts if its signer may sign after l and its key is the
// same in both lists. It decides nothing: Update does.
func (l *List) Signed(raw []byte) (good []string, need int, err error) {
	f, err := decodeFile(raw)
	if err != nil {
		return nil, 0, err
	}
	next, err := decodeList(f.List)
	if err != nil {
		return nil, 0, err
	}
	who, need := Signers(l.content)
	for name, sig := range f.Signatures {
		if slices.Contains(who, name) && verifies(l.content, name, f.List, sig) && verifies(next, name, f.List, sig) {
			good = append(good, name)
		}
	}
	slices.Sort(good)
	return good, need, nil
}

// File returns the exact bytes to store and to hand to another hospital.
func (l *List) File() []byte { return bytes.Clone(l.file) }

// Version only goes up.
func (l *List) Version() uint64 { return l.content.Version }

// Member returns the member called name.
func (l *List) Member(name string) (Member, bool) {
	for _, m := range l.content.Members {
		if m.Name == name {
			return m.clone(), true
		}
	}
	return Member{}, false
}

// Hospitals names the listed hospitals, sorted.
func (l *List) Hospitals() []string {
	var names []string
	for _, m := range l.content.Members {
		if m.Type == "hospital" {
			names = append(names, m.Name)
		}
	}
	slices.Sort(names)
	return names
}

// SigningKey gives the key of a listed hospital. Partners sign no shared entry.
// It makes List an envelope.Directory.
func (l *List) SigningKey(name string) (ed25519.PublicKey, bool) {
	m, ok := l.Member(name)
	if !ok || m.Type != "hospital" {
		return nil, false
	}
	return m.SigningKey, true
}

// HospitalByKey gives the listed hospital that holds key. It is how a caller is
// identified: never by its address or by what it says.
func (l *List) HospitalByKey(key ed25519.PublicKey) (Member, bool) {
	for _, m := range l.content.Members {
		if m.Type == "hospital" && key.Equal(ed25519.PublicKey(m.SigningKey)) {
			return m.clone(), true
		}
	}
	return Member{}, false
}

// SealingKey gives the key records for a member are locked with.
func (l *List) SealingKey(name string) (hpke.PublicKey, bool) {
	m, ok := l.Member(name)
	if !ok {
		return nil, false
	}
	k, err := envelope.KEM().NewPublicKey(m.SealingKey)
	if err != nil {
		return nil, false
	}
	return k, true
}

// NebulaCAs is the content of a node's pki.ca: the authority of every listed
// hospital. A partner is signed by the hospital that sponsors it, so no
// authority of its own is ever trusted.
func (l *List) NebulaCAs() string {
	var b strings.Builder
	for _, m := range l.content.Members {
		if m.Type == "hospital" {
			b.WriteString(strings.TrimSpace(m.NebulaCA) + "\n")
		}
	}
	return b.String()
}

func (m Member) clone() Member {
	m.SigningKey = bytes.Clone(m.SigningKey)
	m.SealingKey = bytes.Clone(m.SealingKey)
	return m
}

// Signers says who may sign the list that follows c, and how many must.
func Signers(c Content) (who []string, need int) {
	if c.Rule != Majority {
		return slices.Clone(c.Founders), needed
	}
	for _, m := range c.Members {
		if m.Type == "hospital" {
			who = append(who, m.Name)
		}
	}
	return who, len(who)/2 + 1
}

// checkSignatures needs enough of c's signers (see Signers), each checked
// against its key in c, and refuses any other signature.
func checkSignatures(f wireFile, c Content) error {
	who, need := Signers(c)
	valid := 0
	for name, sig := range f.Signatures {
		if !slices.Contains(who, name) || !verifies(c, name, f.List, sig) {
			return ErrSignatures
		}
		valid++
	}
	if valid < need {
		return ErrSignatures
	}
	return nil
}

// sameSigners checks every signature again against the signer's key in the
// new list c: a hospital whose key c changes, or that c removes, cannot sign.
func sameSigners(f wireFile, c Content) error {
	for name, sig := range f.Signatures {
		if !verifies(c, name, f.List, sig) {
			return ErrSignatures
		}
	}
	return nil
}

func verifies(c Content, name string, list, sig []byte) bool {
	i := slices.IndexFunc(c.Members, func(m Member) bool { return m.Name == name })
	return i >= 0 && ed25519.VerifyWithOptions(c.Members[i].SigningKey, list, sig, &ed25519.Options{Context: signContext}) == nil
}

func encode(f wireFile) ([]byte, error) {
	raw, err := encMode.Marshal(f)
	if err == nil && len(raw) > maxFile {
		return nil, ErrMalformed
	}
	return raw, err
}

func decodeFile(raw []byte) (wireFile, error) {
	var f wireFile
	if len(raw) > maxFile || decMode.Unmarshal(raw, &f) != nil || len(f.List) == 0 {
		return wireFile{}, ErrMalformed
	}
	if f.Signatures == nil {
		f.Signatures = map[string][]byte{}
	}
	return f, nil
}

func decodeList(raw []byte) (Content, error) {
	var w wireList
	if decMode.Unmarshal(raw, &w) != nil {
		return Content{}, ErrMalformed
	}
	c := Content{Version: w.Version, Founders: w.Founders, Rule: w.Rule}
	for _, m := range w.Members {
		address, errAddress := netip.ParseAddr(m.Address)
		prefix, errRange := netip.ParsePrefix(m.Range)
		if errAddress != nil || errRange != nil {
			return Content{}, ErrMalformed
		}
		c.Members = append(c.Members, Member{m.Name, m.Type, address, prefix, m.NebulaCA, m.SigningKey, m.SealingKey})
	}
	return c, c.validate()
}

func (c Content) validate() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrMalformed}, args...)...)
	}
	if c.Version == 0 {
		return bad("version starts at 1")
	}
	if c.Rule != "" && c.Rule != Majority {
		return bad("unknown rule %q", c.Rule)
	}
	if len(c.Members) > maxMembers {
		return bad("too many members")
	}
	names := map[string]string{} // name to type
	addresses := map[netip.Addr]bool{}
	keys := map[string]bool{}
	for _, m := range c.Members {
		if !memberName.MatchString(m.Name) || names[m.Name] != "" {
			return bad("member name %q is invalid or repeated", m.Name)
		}
		if !slices.Contains(memberTypes, m.Type) {
			return bad("%s: unknown type %q", m.Name, m.Type)
		}
		if !m.Range.IsValid() || !m.Range.Contains(m.Address) || addresses[m.Address] {
			return bad("%s: address is repeated or outside its range", m.Name)
		}
		if len(m.SigningKey) != ed25519.PublicKeySize || keys[string(m.SigningKey)] {
			return bad("%s: signing key is invalid or used twice", m.Name)
		}
		if _, err := envelope.KEM().NewPublicKey(m.SealingKey); err != nil {
			return bad("%s: invalid sealing key", m.Name)
		}
		if (m.Type == "hospital" || m.NebulaCA != "") && !nebulaCertificate(m.NebulaCA) {
			return bad("%s: needs one Nebula authority certificate", m.Name)
		}
		names[m.Name] = m.Type
		addresses[m.Address] = true
		keys[string(m.SigningKey)] = true
	}
	if len(c.Founders) != founders || len(slices.Compact(slices.Sorted(slices.Values(c.Founders)))) != founders {
		return bad("there are %d different founding hospitals", founders)
	}
	for _, name := range c.Founders {
		if names[name] != "hospital" {
			return bad("founder %q is not a listed hospital", name)
		}
	}
	return nil
}

func nebulaCertificate(s string) bool {
	block, rest := pem.Decode([]byte(s))
	return block != nil && strings.HasPrefix(block.Type, "NEBULA CERTIFICATE") && len(bytes.TrimSpace(rest)) == 0
}

func sameNames(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}
