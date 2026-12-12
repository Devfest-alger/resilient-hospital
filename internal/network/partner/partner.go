// Package partner lets a partner laboratory take part through the hospital
// that sponsors it (issue #51, specification M3-19).
//
// A partner is a member of the signed list whose type is not "hospital". The
// list gives it a signing key and a sealing key, but no vote and no file key:
// the agreement counts hospitals only, and the rules refuse any entry locked
// for a partner.
//
// A person gives a partner one request to work on. The grant names one
// partner and one request, so one patient and one kind of work: a
// laboratory does laboratory work only. It is an event of the node's own
// feed, kept like every other event and never changed.
//
// The partner signs its result. On arrival, in this order: size, signature by
// a partner of the signed list, the exact bytes, the partner the result names
// is the one that signed it, a grant for that request, and only then the
// waiting area, where a person must accept it. Only after that can a person
// share it, under the hospital's own signature, naming the partner and the
// person who accepted it. Every refusal is recorded in the audit; the partner
// hears ErrRefused and nothing more.
package partner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/fxamacker/cbor/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/quarantine"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

const (
	// Version is the result format this package writes and accepts.
	Version = 1
	// MaxMessage is the largest signed result, checked before anything is
	// decoded.
	MaxMessage = 16 << 10
	maxValues  = 64

	grantEvent = "partner.granted"
	role       = "partner"
)

// WorkOf is the one kind of work each type of partner may do. Only the
// laboratory is built; clinics and pharmacies follow the same design.
var WorkOf = map[string]string{"lab": "lab"}

var (
	// ErrRefused is the only answer a refused partner, or a person without the
	// right, gets. The reason is in the audit.
	ErrRefused = errors.New("partner: refused")
	// ErrNotAccepted: no person has accepted this result into this patient's
	// file, so it cannot be shared.
	ErrNotAccepted = errors.New("partner: a person has not accepted this result")
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Members is the signed list. *directory.List is one.
type Members interface {
	Member(name string) (directory.Member, bool)
}

// Value is one measured value.
type Value struct {
	Test  string `cbor:"test" json:"test"`
	Value string `cbor:"value" json:"value"`
	Unit  string `cbor:"unit" json:"unit"`
}

// Result is what a partner laboratory signs and sends.
type Result struct {
	Version int     `cbor:"version"`
	ID      string  `cbor:"id"`      // chosen by the partner, unique for it
	Partner string  `cbor:"partner"` // must be the signer
	Request string  `cbor:"request"` // the request it was given
	Made    int64   `cbor:"made"`    // Unix seconds, as the partner says
	Values  []Value `cbor:"values"`
	Note    string  `cbor:"note,omitempty"`
}

func (r Result) validate() error {
	if r.Version != Version {
		return fmt.Errorf("version %d is not supported", r.Version)
	}
	for name, id := range map[string]string{"id": r.ID, "partner": r.Partner, "request": r.Request} {
		if !identifier.MatchString(id) {
			return fmt.Errorf("%s is not a valid identifier", name)
		}
	}
	if len(r.Values) == 0 || len(r.Values) > maxValues {
		return fmt.Errorf("1 to %d values", maxValues)
	}
	for _, v := range r.Values {
		if strings.TrimSpace(v.Test) == "" || strings.TrimSpace(v.Value) == "" || len(v.Test) > 100 || len(v.Value) > 100 || len(v.Unit) > 30 {
			return errors.New("a value needs a test and a value, each at most 100 characters")
		}
	}
	if len(r.Note) > 1000 || r.Made <= 0 {
		return errors.New("note too long, or no time made")
	}
	return nil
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
		MaxArrayElements:  maxValues,
		MaxMapPairs:       16,
		MaxNestedLevels:   4,
	}.DecMode()
	if err != nil {
		panic(err)
	}
	return enc, dec
}

// partnerKeys gives the signing key of partners only, from the signed list.
// A hospital's key never signs a partner's result.
type partnerKeys struct{ m Members }

func (k partnerKeys) SigningKey(name string) (ed25519.PublicKey, bool) {
	m, ok := k.m.Member(name)
	if !ok || m.Type == "hospital" || WorkOf[m.Type] == "" {
		return nil, false
	}
	return m.SigningKey, true
}

// Config is what Partners works with, on the hospital's gateway.
type Config struct {
	DB       *sql.DB // the node's: the grants are events of its feed
	Log      *feed.Log
	Hospital *hospital.Service
	Audit    hospital.Auditor
	Members  func() (Members, error)
	Held     string // path of the waiting area's database
}

// Partners is the hospital's side of its partners.
type Partners struct {
	c Config
	// share is held while a result is shared, so two people sharing the
	// same result at once give one entry, not two.
	share sync.Mutex
	// Held is the waiting area. A person accepts or refuses a result there.
	Held *quarantine.Store
}

func New(c Config) (*Partners, error) {
	if c.DB == nil || c.Log == nil || c.Hospital == nil || c.Audit == nil || c.Members == nil {
		return nil, errors.New("partner: incomplete configuration")
	}
	p := &Partners{c: c}
	var err error
	p.Held, err = quarantine.Open(c.Held, patients{c.DB, c.Hospital}, orders{c.Hospital}, recorder{c.Audit})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Partners) Close() error { return p.Held.Close() }

// record writes one audit line. An error means the action must not happen.
func (p *Partners) record(ctx context.Context, who, role, patient, action, decision, reason string, to ...string) error {
	_, err := p.c.Audit.Append(ctx, audit.Record{Who: who, Role: role, Patient: patient, Action: action,
		Decision: decision, Reason: reason, Recipients: to})
	return err
}

// refuse records a refusal and returns ErrRefused, whatever the audit says.
func (p *Partners) refuse(ctx context.Context, who, role, patient, action, reason string) error {
	if who == "" {
		who = "unknown"
	}
	if err := p.record(ctx, who, role, patient, action, audit.Denied, reason); err != nil {
		return fmt.Errorf("%w (and the refusal could not be recorded: %v)", ErrRefused, err)
	}
	return ErrRefused
}

func roles(by staff.Person) string {
	var r []string
	for _, x := range by.Roles {
		r = append(r, x.Role)
	}
	if len(r) == 0 {
		return "none"
	}
	return strings.Join(r, ", ")
}

// partnerWork gives the kind of work of a listed partner, from our list only.
func (p *Partners) partnerWork(name string) (string, bool) {
	m, err := p.c.Members()
	if err != nil {
		return "", false
	}
	member, ok := m.Member(name)
	if !ok || member.Type == "hospital" {
		return "", false
	}
	work, ok := WorkOf[member.Type]
	return work, ok
}

func open(r hospital.Request) bool {
	return slices.Contains([]string{hospital.Requested, hospital.Accepted, hospital.InProgress}, r.State)
}

type grant struct {
	Partner string `json:"partner"`
	Kind    string `json:"kind"`
	Patient string `json:"patient"`
}

// Grant gives partner one request to work on. Only a person allowed to share
// a file gives it, only for an open request of the partner's kind of work.
// The same grant twice is kept once.
func (p *Partners) Grant(ctx context.Context, by staff.Person, partner, request string) error {
	const action = "partner.grant"
	if !by.Can(staff.ShareFile) {
		return p.refuse(ctx, by.ID, roles(by), "", action, "the role does not allow it")
	}
	work, ok := p.partnerWork(partner)
	if !ok {
		return p.refuse(ctx, by.ID, roles(by), "", action, "not a partner of the signed list: "+trim(partner))
	}
	r, err := p.c.Hospital.Request(ctx, request)
	if errors.Is(err, hospital.ErrNotFound) {
		return p.refuse(ctx, by.ID, roles(by), "", action, "no such request")
	}
	if err != nil {
		return err
	}
	if r.Kind != work || !open(r) {
		return p.refuse(ctx, by.ID, roles(by), r.Patient, action, "a "+r.Kind+" request in state "+r.State+" for a "+work+" partner")
	}
	granted, err := p.granted(ctx, partner, work, request)
	if err != nil || granted != "" {
		return err
	}
	data, err := json.Marshal(grant{partner, work, r.Patient})
	if err != nil {
		return err
	}
	// Audit first: a grant nobody can see must not happen.
	if err := p.record(ctx, by.ID, roles(by), r.Patient, action, audit.Allowed, work+" request "+request, partner); err != nil {
		return err
	}
	_, err = p.c.Log.Write(ctx, feed.Draft{Type: grantEvent, By: by.ID, Subject: request, Data: data})
	return err
}

// granted gives the patient of request if partner was given it for work.
func (p *Partners) granted(ctx context.Context, partner, work, request string) (string, error) {
	var patient string
	err := p.c.DB.QueryRowContext(ctx, `SELECT json_extract(data, '$.patient') FROM events
		WHERE type = ? AND subject = ? AND json_extract(data, '$.partner') = ? AND json_extract(data, '$.kind') = ?
		ORDER BY seq LIMIT 1`, grantEvent, request, partner, work).Scan(&patient)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return patient, err
}

// Work is a request a partner was given.
type Work struct {
	Request  string `json:"request"`
	Kind     string `json:"kind"`
	Patient  string `json:"patient"`
	Priority string `json:"priority"`
	Reason   string `json:"reason"`
}

// Ask gives a partner the open requests of one kind it was given for one
// patient. Partners have no connection of their own: a member of staff asks
// on the partner's behalf, and partner must be a partner of the signed list.
// Anything else is refused and recorded under the partner's name: another
// patient, another kind of work, a hospital, a stranger.
func (p *Partners) Ask(ctx context.Context, partner, kind, patient string) ([]Work, error) {
	const action = "partner.read"
	work, ok := p.partnerWork(partner)
	if !ok {
		return nil, p.refuse(ctx, partner, role, patient, action, "not a partner of the signed list")
	}
	if kind != work {
		return nil, p.refuse(ctx, partner, role, patient, action, "asked for "+trim(kind)+" work, may do "+work)
	}
	rows, err := p.c.DB.QueryContext(ctx, `SELECT DISTINCT subject FROM events
		WHERE type = ? AND json_extract(data, '$.partner') = ? AND json_extract(data, '$.kind') = ? AND json_extract(data, '$.patient') = ?
		ORDER BY seq`, grantEvent, partner, work, patient)
	if err != nil {
		return nil, p.refuse(ctx, partner, role, patient, action, "could not check the grants")
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, p.refuse(ctx, partner, role, patient, action, "could not check the grants")
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, p.refuse(ctx, partner, role, patient, action, "could not finish checking grants")
	}
	rows.Close()
	var out []Work
	for _, id := range ids {
		r, err := p.c.Hospital.Request(ctx, id)
		if err != nil {
			return nil, p.refuse(ctx, partner, role, patient, action, "could not read a granted request")
		}
		// The grant names the request; the request must still say so.
		if r.Patient == patient && r.Kind == work && open(r) {
			out = append(out, Work{r.ID, r.Kind, r.Patient, r.Priority, r.Reason})
		}
	}
	if len(out) == 0 {
		return nil, p.refuse(ctx, partner, role, patient, action, "no open "+work+" request given for this patient")
	}
	if err := p.record(ctx, partner, role, patient, action, audit.Allowed, fmt.Sprintf("%d %s requests", len(out), work)); err != nil {
		return nil, ErrRefused
	}
	return out, nil
}

// Receive takes a partner's signed result into the waiting area, where a
// person decides. The same result twice is held once.
func (p *Partners) Receive(ctx context.Context, raw []byte) error {
	const action = "partner.result"
	members, err := p.c.Members()
	if err != nil {
		return p.refuse(ctx, "", role, "", action, "no signed list")
	}
	body, signer, err := envelope.VerifyPartner(raw, partnerKeys{members}, MaxMessage)
	if err != nil {
		return p.refuse(ctx, "", role, "", action, "signature: "+err.Error())
	}
	// Signed by a listed partner. Only now decode what it says, one way only.
	var r Result
	if err := decMode.Unmarshal(body, &r); err != nil {
		return p.refuse(ctx, signer, role, "", action, "malformed")
	}
	if again, err := encMode.Marshal(r); err != nil || !bytes.Equal(again, body) {
		return p.refuse(ctx, signer, role, "", action, "not written the one accepted way")
	}
	if err := r.validate(); err != nil {
		return p.refuse(ctx, signer, role, "", action, err.Error())
	}
	if r.Partner != signer {
		return p.refuse(ctx, signer, role, "", action, "names another partner")
	}
	work, ok := p.partnerWork(signer)
	if !ok {
		return p.refuse(ctx, signer, role, "", action, "not a partner of the signed list")
	}
	req, err := p.c.Hospital.Request(ctx, r.Request)
	if err != nil {
		return p.refuse(ctx, signer, role, "", action, "no such request")
	}
	patient, err := p.granted(ctx, signer, work, r.Request)
	if err != nil || patient == "" || patient != req.Patient || req.Kind != work || !open(req) {
		return p.refuse(ctx, signer, role, req.Patient, action, "no open "+work+" request given to this partner")
	}
	d, err := p.c.Hospital.Get(ctx, patient)
	if err != nil {
		return p.refuse(ctx, signer, role, patient, action, "no such patient")
	}
	// What the partner claims about the patient is nothing: it was given a
	// request. The identity a person compares is this hospital's own.
	in := quarantine.Incoming{From: signer, EntryID: r.ID, Type: "lab", Claimed: identity(d.Patient), OrderID: r.Request, Payload: raw}
	if err := p.record(ctx, signer, role, patient, action, audit.Allowed, "hold "+r.ID+" for a person to decide"); err != nil {
		return ErrRefused
	}
	if err := p.Held.Hold(ctx, in); err != nil {
		return p.refuse(ctx, signer, role, patient, action, "not held: "+err.Error())
	}
	return nil
}

// Details is what a shared partner result carries.
type Details struct {
	MadeBy     string  `cbor:"made_by" json:"made_by"`
	AcceptedBy string  `cbor:"accepted_by" json:"accepted_by"`
	Result     string  `cbor:"partner_result" json:"partner_result"`
	Request    string  `cbor:"request" json:"request"`
	Values     []Value `cbor:"values" json:"values"`
	Note       string  `cbor:"note,omitempty" json:"note,omitempty"`
}

// Share puts a result a person accepted into the patient's shared file,
// under this hospital's signature, naming the partner and the person who
// accepted it. Only a person allowed to share does it. A result shared once
// is not shared again: the same entry is returned.
func (p *Partners) Share(ctx context.Context, files *shared.Files, file, patient string, by staff.Person, partner, id string) (shared.Result, error) {
	const action = "file.share"
	if !by.Can(staff.ShareFile) {
		return shared.Result{}, p.refuse(ctx, by.ID, roles(by), patient, action, "the role does not allow it")
	}
	// A local patient ID and an arbitrary file ID are not a binding. Resolve
	// the hospital's stored link, or the keyed NIN match, before sharing.
	var linked string
	err := p.c.DB.QueryRowContext(ctx, `SELECT file_id FROM shared_files WHERE patient = ?`, patient).Scan(&linked)
	if errors.Is(err, sql.ErrNoRows) {
		d, getErr := p.c.Hospital.Get(ctx, patient)
		if getErr != nil || d.NIN == "" {
			return shared.Result{}, p.refuse(ctx, by.ID, roles(by), patient, action, "no verified file link")
		}
		linked, err = files.Find(ctx, d.NIN)
	}
	if err != nil || linked != file {
		return shared.Result{}, p.refuse(ctx, by.ID, roles(by), patient, action, "file does not belong to accepted patient")
	}
	p.share.Lock()
	defer p.share.Unlock()
	accepted, err := p.Held.FileEntries(ctx, patient)
	if err != nil {
		return shared.Result{}, err
	}
	i := slices.IndexFunc(accepted, func(in quarantine.Incoming) bool { return in.From == partner && in.EntryID == id })
	if i < 0 {
		return shared.Result{}, ErrNotAccepted
	}
	acceptedBy, _, status, err := p.Held.Decided(ctx, partner, id)
	if err != nil {
		return shared.Result{}, err
	}
	if status != "accepted" {
		return shared.Result{}, ErrNotAccepted
	}
	// The exact bytes held, checked again against today's list.
	members, err := p.c.Members()
	if err != nil {
		return shared.Result{}, err
	}
	body, signer, err := envelope.VerifyPartner(accepted[i].Payload, partnerKeys{members}, MaxMessage)
	var r Result
	if err != nil || signer != partner || decMode.Unmarshal(body, &r) != nil || r.Partner != partner || r.ID != id {
		return shared.Result{}, p.refuse(ctx, by.ID, roles(by), patient, action, "the held result no longer checks")
	}

	all, err := files.Read(ctx, file)
	if err != nil {
		return shared.Result{}, err
	}
	for _, e := range all {
		if e.Type != "lab" || e.Details == nil || e.Answer != rules.Accepted {
			continue
		}
		var d Details
		if raw, err := cbor.Marshal(e.Details); err == nil && cbor.Unmarshal(raw, &d) == nil && d.MadeBy == partner && d.Result == id {
			return shared.Result{EntryID: e.EntryID, Position: e.Position, Decision: e.Decision}, nil
		}
	}
	d := Details{MadeBy: partner, AcceptedBy: acceptedBy, Result: id, Request: r.Request, Values: r.Values, Note: r.Note}
	text := "Made by " + partner + ", accepted by " + acceptedBy
	if err := p.record(ctx, by.ID, roles(by), patient, action, audit.Allowed, "share accepted partner result "+partner+"/"+id); err != nil {
		return shared.Result{}, err
	}
	res, err := files.Share(ctx, file, by.ID, "lab", text, d, nil)
	if err != nil {
		return shared.Result{}, err
	}
	if err := p.record(ctx, by.ID, roles(by), patient, action, audit.Allowed, "partner result "+partner+"/"+id+" as "+res.EntryID+": "+res.Answer); err != nil {
		return res, err
	}
	return res, nil
}

func trim(s string) string {
	if len(s) > 64 {
		return s[:64]
	}
	return s
}

func identity(p hospital.Patient) quarantine.Identity {
	name := p.NameFR
	if name == "" {
		name = p.NameAR
	}
	return quarantine.Identity{NIN: p.NIN, Name: name, BirthDate: p.BirthDate, Sex: p.Sex}
}

// patients is the hospital's patient index, as the waiting area asks it.
type patients struct {
	db *sql.DB
	h  *hospital.Service
}

func (x patients) Get(ctx context.Context, id string) (quarantine.Patient, bool, error) {
	d, err := x.h.Get(ctx, id)
	if errors.Is(err, hospital.ErrNotFound) {
		return quarantine.Patient{}, false, nil
	}
	if err != nil {
		return quarantine.Patient{}, false, err
	}
	return quarantine.Patient{ID: d.ID, Identity: identity(d.Patient)}, true, nil
}

func (x patients) FindByNIN(ctx context.Context, nin string) (quarantine.Patient, bool, error) {
	if strings.TrimSpace(nin) == "" {
		return quarantine.Patient{}, false, nil
	}
	var id string
	err := x.db.QueryRowContext(ctx, `SELECT id FROM patients WHERE nin = ? ORDER BY id LIMIT 1`, nin).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return quarantine.Patient{}, false, nil
	}
	if err != nil {
		return quarantine.Patient{}, false, err
	}
	return x.Get(ctx, id)
}

// Create is refused: a partner's result answers a request of a patient who
// is already here.
func (patients) Create(context.Context, quarantine.Identity) (quarantine.Patient, error) {
	return quarantine.Patient{}, errors.New("partner: a partner's result never creates a patient")
}

// orders says whether a laboratory request is still open for the patient.
type orders struct{ h *hospital.Service }

func (o orders) IsOpen(ctx context.Context, patient, request string) (bool, error) {
	r, err := o.h.Request(ctx, request)
	if errors.Is(err, hospital.ErrNotFound) {
		return false, nil
	}
	return err == nil && r.Patient == patient && r.Kind == "lab" && open(r), err
}

// recorder writes the waiting area's decisions to the audit.
type recorder struct{ a hospital.Auditor }

func (r recorder) Record(ctx context.Context, who, role, patient, action, decision, reason string) error {
	_, err := r.a.Append(ctx, audit.Record{Who: who, Role: role, Patient: patient, Action: action, Decision: decision, Reason: reason})
	return err
}
