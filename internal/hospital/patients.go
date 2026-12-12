package hospital

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/feed"
	"github.com/Devfest-alger/resilient-hospital/internal/staff"
)

// Patient event types, from the shared contracts.
const (
	eventRegistered  = "patient.registered"
	eventProvisional = "patient.provisional"
	eventConfirmed   = "patient.confirmed"
	eventLinked      = "patient.linked"
	eventUnlinked    = "patient.unlinked"
)

// writers says which department may write each patient event. Admission owns
// identities; maternity, which is also the emergency, may open a provisional
// patient.
var writers = map[string][]string{
	eventRegistered:  {"admission"},
	eventProvisional: {"admission", "maternity"},
	eventConfirmed:   {"admission"},
	eventLinked:      {"admission"},
	eventUnlinked:    {"admission"},
}

const maxResults = 50

var (
	nin            = regexp.MustCompile(`^[0-9]{6,20}$`)
	hospitalNumber = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9/-]{0,31}$`)
)

// Identity is what is known about who a patient is. Every field is optional
// on its own; Register and Provisional say what they need.
type Identity struct {
	NameFR         string `json:"name_fr,omitempty"` // in French (Latin) letters
	NameAR         string `json:"name_ar,omitempty"` // in Arabic letters
	Sex            string `json:"sex"`               // F, M, or U when unknown
	BirthDate      string `json:"birth_date,omitempty"`
	ApproxAge      *int   `json:"approx_age,omitempty"` // input only: travels as a birth year
	BirthYear      int    `json:"approx_birth_year,omitempty"`
	NIN            string `json:"nin,omitempty"`
	HospitalNumber string `json:"hospital_number,omitempty"`

	// As is the department acting, chosen by the server, never by the
	// screen. Empty: the first one of this node allowed to.
	As string `json:"-"`
}

// patientEvent is the data of a registration, provisional patient or
// confirmation: the identity, and the department that wrote it.
type patientEvent struct {
	Identity
	Department string `json:"department"`
}

// acting is the department, run here, that writes an event of this type.
func (s *Service) acting(typ, as string) (string, error) {
	ok := func(d string) bool { return slices.Contains(s.here, d) && slices.Contains(writers[typ], d) }
	if as != "" {
		if !ok(as) {
			return "", ErrNotHere
		}
		return as, nil
	}
	if i := slices.IndexFunc(s.here, ok); i >= 0 {
		return s.here[i], nil
	}
	return "", ErrNotHere
}

// Patient is one record.
type Patient struct {
	ID string `json:"id"`
	Identity
	Confirmed         bool   `json:"identity_confirmed"`
	RegisteredAt      string `json:"registered_at"`
	By                string `json:"registered_by"`
	In                string `json:"registered_in"` // the department
	PossibleDuplicate bool   `json:"possible_duplicate"`
}

// Detail is a patient with the records around it.
type Detail struct {
	Patient
	Linked     []Patient `json:"linked"`
	Duplicates []Patient `json:"possible_duplicates"`
}

// ExistsError says the identity is already another patient's.
type ExistsError struct{ Patient Patient }

func (e *ExistsError) Error() string {
	return "This national number already belongs to patient " + e.Patient.ID + "."
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}

// clean checks an identity and turns an approximate age into a birth year.
// full asks for what a registration needs: a name, a sex and a birth.
func (s *Service) clean(in Identity, full bool) (Identity, error) {
	in.NameFR, in.NameAR = strings.TrimSpace(in.NameFR), strings.TrimSpace(in.NameAR)
	in.NIN, in.HospitalNumber = strings.TrimSpace(in.NIN), strings.TrimSpace(in.HospitalNumber)
	for _, name := range []string{in.NameFR, in.NameAR} {
		if len(name) > 128 || strings.ContainsFunc(name, unicode.IsControl) {
			return in, invalid("a name is at most 128 letters, with no control characters")
		}
	}
	if !slices.Contains([]string{"F", "M", "U"}, in.Sex) {
		return in, invalid("sex is F, M or U")
	}
	if in.NIN != "" && !nin.MatchString(in.NIN) {
		return in, invalid("the national number is 6 to 20 digits")
	}
	if in.HospitalNumber != "" && !hospitalNumber.MatchString(in.HospitalNumber) {
		return in, invalid("the hospital number is up to 32 letters, digits, / and -")
	}
	if in.BirthDate != "" && in.ApproxAge != nil {
		return in, invalid("give a birth date or an approximate age, not both")
	}
	now := s.now()
	if in.BirthDate != "" {
		d, err := time.Parse(time.DateOnly, in.BirthDate)
		if err != nil || d.After(now) || d.Year() < 1900 {
			return in, invalid("the birth date is YYYY-MM-DD, not in the future")
		}
		in.BirthYear = d.Year()
	}
	if in.ApproxAge != nil {
		if *in.ApproxAge < 0 || *in.ApproxAge > 130 {
			return in, invalid("the approximate age is 0 to 130")
		}
		in.BirthYear = now.Year() - *in.ApproxAge
		in.ApproxAge = nil
	}
	if in.BirthYear == 0 {
		return in, invalid("give a birth date or an approximate age")
	}
	if in.Sex == "U" && full {
		return in, invalid("sex is F or M")
	}
	if full && in.NameFR == "" && in.NameAR == "" {
		return in, invalid("give a name, in French or Arabic letters")
	}
	return in, nil
}

// Register adds a patient with a known identity. A national number already
// used on this machine gives back that patient instead.
func (s *Service) Register(ctx context.Context, by string, in Identity) (Patient, error) {
	return s.open(ctx, by, eventRegistered, in, true)
}

// Provisional opens a patient with only a sex and an approximate age, so that
// care never waits for papers. It is marked "identity not confirmed".
func (s *Service) Provisional(ctx context.Context, by string, in Identity) (Patient, error) {
	return s.open(ctx, by, eventProvisional, in, false)
}

func (s *Service) open(ctx context.Context, by, typ string, in Identity, full bool) (Patient, error) {
	dept, err := s.acting(typ, in.As)
	if err != nil {
		return Patient{}, err
	}
	in, err = s.clean(in, full)
	if err != nil {
		return Patient{}, err
	}
	id := "P" + ulid.Make().String()
	if _, err := s.write(ctx, by, typ, id, patientEvent{in, dept}, func(tx *sql.Tx) error { return usedNIN(ctx, tx, in.NIN, id) }); err != nil {
		return Patient{}, err
	}
	return s.patient(ctx, s.db, id)
}

// Confirm gives a provisional patient its identity.
func (s *Service) Confirm(ctx context.Context, by, id string, in Identity) (Patient, error) {
	in, err := s.clean(in, true)
	if err != nil {
		return Patient{}, err
	}
	dept, err := s.acting(eventConfirmed, in.As)
	if err != nil {
		return Patient{}, err
	}
	_, err = s.write(ctx, by, eventConfirmed, id, patientEvent{in, dept}, func(tx *sql.Tx) error {
		p, err := s.patient(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.Confirmed {
			return invalid("this identity is already confirmed")
		}
		return usedNIN(ctx, tx, in.NIN, id)
	})
	if err != nil {
		return Patient{}, err
	}
	return s.patient(ctx, s.db, id)
}

type linkData struct {
	Other      string `json:"other"`
	Department string `json:"department"`
}

// Link says that two records are one person, or undoes it. Nothing is merged:
// both records stay, and each shows the other.
func (s *Service) Link(ctx context.Context, by, id, other string, linked bool) error {
	if id == other {
		return invalid("a record cannot be linked to itself")
	}
	typ := eventLinked
	if !linked {
		typ = eventUnlinked
	}
	dept, err := s.acting(typ, "")
	if err != nil {
		return err
	}
	_, err = s.write(ctx, by, typ, id, linkData{other, dept}, func(tx *sql.Tx) error {
		for _, p := range []string{id, other} {
			if _, err := s.patient(ctx, tx, p); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

func usedNIN(ctx context.Context, tx *sql.Tx, n, id string) error {
	if n == "" {
		return nil
	}
	var other string
	err := tx.QueryRowContext(ctx, `SELECT id FROM patients WHERE nin = ? AND id <> ? ORDER BY registered_at LIMIT 1`, n, id).Scan(&other)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	p, err := (&Service{}).patient(ctx, tx, other)
	if err != nil {
		return err
	}
	return &ExistsError{p}
}

// applyPatient makes the change an event describes, here or on any node that
// receives it. from are the departments of the node that wrote it: the
// department the event names must be one of them, and allowed to write it.
// Receiving an event twice, or a confirmation before the provisional record
// it confirms, changes nothing more.
func applyPatient(ctx context.Context, tx *sql.Tx, from []string, e feed.Event) error {
	allowed, known := writers[e.Type]
	if !known {
		return invalid("unknown event %q", e.Type)
	}
	writer := func(d string) error {
		if !slices.Contains(from, d) || !slices.Contains(allowed, d) {
			return invalid("%v may not write %s for %q", from, e.Type, d)
		}
		return nil
	}
	if e.Type == eventLinked || e.Type == eventUnlinked {
		var d linkData
		if err := strict(e.Data, &d); err != nil || d.Other == "" || d.Other == e.Subject {
			return invalid("bad link")
		}
		if err := writer(d.Department); err != nil {
			return err
		}
		a, b := min(e.Subject, d.Other), max(e.Subject, d.Other)
		_, err := tx.ExecContext(ctx,
			`INSERT INTO patient_links (a, b, linked, at, by) VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT (a, b) DO UPDATE SET linked = excluded.linked, at = excluded.at, by = excluded.by`,
			a, b, e.Type == eventLinked, e.At, e.By)
		return err
	}
	var pe patientEvent
	if err := strict(e.Data, &pe); err != nil {
		return invalid("%v", err)
	}
	if err := writer(pe.Department); err != nil {
		return err
	}
	in, node := pe.Identity, pe.Department
	if in.ApproxAge != nil || in.BirthYear < 1900 || in.BirthYear > 9999 {
		return invalid("bad birth")
	}
	if in.BirthDate != "" {
		d, err := time.Parse(time.DateOnly, in.BirthDate)
		if err != nil || d.Year() != in.BirthYear {
			return invalid("bad birth date")
		}
	}
	full := e.Type != eventProvisional
	if _, err := (&Service{now: func() time.Time { return time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC) }}).clean(in, full); err != nil {
		return err
	}
	conflict := `ON CONFLICT (id) DO NOTHING`
	if e.Type == eventConfirmed {
		// The record may not have arrived yet: the confirmation creates it.
		conflict = `ON CONFLICT (id) DO UPDATE SET name_fr = excluded.name_fr, name_ar = excluded.name_ar,
			norm_fr = excluded.norm_fr, norm_ar = excluded.norm_ar, sex = excluded.sex,
			birth_date = excluded.birth_date, birth_year = excluded.birth_year, nin = excluded.nin,
			hospital_number = excluded.hospital_number, confirmed = 1`
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO patients (id, name_fr, name_ar, norm_fr, norm_ar, sex, birth_date, birth_year, nin,
			hospital_number, confirmed, registered_at, registered_by, registered_in)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) `+conflict,
		e.Subject, in.NameFR, in.NameAR, normalize(in.NameFR), normalize(in.NameAR), in.Sex, in.BirthDate, in.BirthYear,
		in.NIN, in.HospitalNumber, full, e.At, e.By, node)
	return err
}

// strict decodes exactly one JSON object with no unknown field.
func strict(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

// fold makes spellings that staff type differently compare equal.
var fold = map[rune]rune{
	'أ': 'ا', 'إ': 'ا', 'آ': 'ا', 'ٱ': 'ا', 'ى': 'ي', 'ئ': 'ي', 'ؤ': 'و', 'ة': 'ه',
	'é': 'e', 'è': 'e', 'ê': 'e', 'ë': 'e', 'à': 'a', 'â': 'a', 'ä': 'a', 'î': 'i', 'ï': 'i',
	'ô': 'o', 'ö': 'o', 'ù': 'u', 'û': 'u', 'ü': 'u', 'ç': 'c',
}

// normalize is how names are compared: lower case, without Arabic short
// vowels or tatweel, with common letter variants folded, and one space
// between words.
func normalize(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		if (r >= 0x064B && r <= 0x0652) || r == 0x0640 || r == 0x0670 {
			continue
		}
		if f, ok := fold[r]; ok {
			r = f
		}
		if unicode.IsSpace(r) || r == '-' || r == '\'' || r == '.' {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

type querier interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

const columns = `id, name_fr, name_ar, sex, birth_date, birth_year, nin, hospital_number, confirmed, registered_at, registered_by, registered_in`

func scan(row interface{ Scan(...any) error }) (Patient, error) {
	var p Patient
	err := row.Scan(&p.ID, &p.NameFR, &p.NameAR, &p.Sex, &p.BirthDate, &p.BirthYear, &p.NIN, &p.HospitalNumber,
		&p.Confirmed, &p.RegisteredAt, &p.By, &p.In)
	return p, err
}

func (s *Service) patient(ctx context.Context, q querier, id string) (Patient, error) {
	p, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM patients WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Patient{}, ErrNotFound
	}
	return p, err
}

func list(ctx context.Context, q querier, query string, args ...any) ([]Patient, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Patient{}
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Search finds patients by name in either alphabet, birth date, national
// number or hospital number. It never picks one: everyone who matches is
// shown, at most 50.
func (s *Service) Search(ctx context.Context, q string) ([]Patient, error) {
	q = strings.TrimSpace(q)
	name := normalize(q)
	if len([]rune(name)) < 2 || len(q) > 128 {
		return nil, invalid("search with at least two letters or digits")
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(name) + "%"
	found, err := list(ctx, s.db, `SELECT `+columns+` FROM patients
		WHERE nin = ? OR hospital_number = ? OR birth_date = ?
		   OR norm_fr LIKE ? ESCAPE '\' OR norm_ar LIKE ? ESCAPE '\'
		ORDER BY norm_fr, norm_ar, id LIMIT ?`, q, q, q, like, like, maxResults)
	if err != nil {
		return nil, err
	}
	for i := range found {
		d, err := s.duplicates(ctx, found[i])
		if err != nil {
			return nil, err
		}
		found[i].PossibleDuplicate = len(d) > 0
	}
	return found, nil
}

// Get gives a patient with its linked records and possible duplicates.
func (s *Service) Get(ctx context.Context, id string) (Detail, error) {
	p, err := s.patient(ctx, s.db, id)
	if err != nil {
		return Detail{}, err
	}
	linked, err := list(ctx, s.db, `SELECT `+columns+` FROM patients WHERE id IN (
		SELECT b FROM patient_links WHERE a = ? AND linked UNION SELECT a FROM patient_links WHERE b = ? AND linked)
		ORDER BY id`, id, id)
	if err != nil {
		return Detail{}, err
	}
	dup, err := s.duplicates(ctx, p)
	if err != nil {
		return Detail{}, err
	}
	p.PossibleDuplicate = len(dup) > 0
	return Detail{p, linked, dup}, nil
}

// duplicates are other records that may be the same person, and are not
// linked to it: the same national number, or the same name with a compatible
// sex and a birth year at most two years apart. A person decides; nothing
// merges by itself.
func (s *Service) duplicates(ctx context.Context, p Patient) ([]Patient, error) {
	fr, ar := normalize(p.NameFR), normalize(p.NameAR)
	candidates, err := list(ctx, s.db, `SELECT `+columns+` FROM patients
		WHERE id <> ? AND ((nin <> '' AND nin = ?) OR (norm_fr <> '' AND norm_fr = ?) OR (norm_ar <> '' AND norm_ar = ?))
		AND id NOT IN (SELECT b FROM patient_links WHERE a = ? AND linked UNION SELECT a FROM patient_links WHERE b = ? AND linked)
		ORDER BY id LIMIT ?`, p.ID, p.NIN, fr, ar, p.ID, p.ID, maxResults)
	if err != nil {
		return nil, err
	}
	out := []Patient{}
	for _, c := range candidates {
		sameNIN := p.NIN != "" && c.NIN == p.NIN
		sex := c.Sex == p.Sex || c.Sex == "U" || p.Sex == "U"
		years := c.BirthYear - p.BirthYear
		if sameNIN || (sex && years >= -2 && years <= 2) {
			out = append(out, c)
		}
	}
	return out, nil
}

// Routes adds the patient and request calls of the shared contracts, plus
// unlink.
func (s *Service) Routes(mux *http.ServeMux) {
	s.requestRoutes(mux)
	s.stayRoutes(mux)
	s.careRoutes(mux)
	s.stockRoutes(mux)
	s.labRoutes(mux)
	s.pharmacyRoutes(mux)
	s.slotRoutes(mux)
	s.imagingRoutes(mux)
	s.surgeryRoutes(mux)
	mux.Handle("GET /api/patients", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		found, err := s.Search(r.Context(), r.URL.Query().Get("q"))
		if err == nil {
			err = s.viewed(r, "", fmt.Sprintf("search, %d found", len(found)))
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, found)
	})))
	mux.Handle("GET /api/patients/{id}", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d, err := s.Get(r.Context(), r.PathValue("id"))
		if err == nil {
			err = s.viewed(r, r.PathValue("id"), "identity")
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, d)
	})))
	// Who may write depends on what is asked, so it is checked inside.
	mux.Handle("POST /api/patients", s.staff.Require(staff.ReadIdentity, http.HandlerFunc(s.postPatient)))
	mux.Handle("POST /api/patients/{id}/confirm", s.staff.Require(staff.Register, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in Identity
		if !read(w, r, &in) {
			return
		}
		p, _ := staff.Signed(r.Context())
		got, err := s.Confirm(r.Context(), p.ID, r.PathValue("id"), in)
		if err != nil {
			s.fail(w, err)
			return
		}
		answer(w, got)
	})))
	for path, linked := range map[string]bool{"link": true, "unlink": false} {
		mux.Handle("POST /api/patients/{id}/"+path, s.staff.Require(staff.Register, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				Other string `json:"other"`
			}
			if !read(w, r, &in) {
				return
			}
			p, _ := staff.Signed(r.Context())
			if err := s.Link(r.Context(), p.ID, r.PathValue("id"), in.Other, linked); err != nil {
				s.fail(w, err)
				return
			}
			d, err := s.Get(r.Context(), r.PathValue("id"))
			if err != nil {
				s.fail(w, err)
				return
			}
			answer(w, d)
		})))
	}
}

func (s *Service) postPatient(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Identity
		Provisional bool `json:"provisional"`
	}
	if !read(w, r, &in) {
		return
	}
	in.BirthYear = 0 // computed here, never taken from the screen
	p, _ := staff.Signed(r.Context())
	var got Patient
	var err error
	switch {
	case in.Provisional && (p.Can(staff.Register) || p.CanIn(staff.OpenProvisional, "maternity")):
		in.As = "admission"
		if !p.Can(staff.Register) {
			in.As = "maternity"
		}
		got, err = s.Provisional(r.Context(), p.ID, in.Identity)
	case in.Provisional:
		s.deny(w, r, p, staff.OpenProvisional)
		return
	case p.Can(staff.Register):
		in.As = "admission"
		got, err = s.Register(r.Context(), p.ID, in.Identity)
	default:
		s.deny(w, r, p, staff.Register)
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	answer(w, got)
}
