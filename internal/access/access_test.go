package access

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

// Invented names, keys and IDs only.
const amina = "file-amina"

var (
	ctx = context.Background()
	now = time.Unix(1_800_000_000, 0)
)

const testCA = "-----BEGIN NEBULA CERTIFICATE V2-----\naW52ZW50ZWQ=\n-----END NEBULA CERTIFICATE V2-----\n"

func key(name string) ed25519.PrivateKey {
	s := sha256.Sum256([]byte("test sign " + name))
	return ed25519.NewKeyFromSeed(s[:])
}

func members(t *testing.T) *directory.List {
	t.Helper()
	c := directory.Content{Version: 1, Founders: []string{"A", "B", "C"}}
	for i, m := range []struct{ name, kind string }{
		{"A", "hospital"}, {"B", "hospital"}, {"C", "hospital"}, {"D", "hospital"},
		{"PH", "pharmacy"}, {"LAB", "lab"}, {"CL", "clinic"},
	} {
		s := sha256.Sum256([]byte("test seal " + m.name))
		k, err := envelope.KEM().DeriveKeyPair(s[:])
		if err != nil {
			t.Fatal(err)
		}
		ip := netip.AddrFrom4([4]byte{10, 42, byte(i + 1), 1})
		x := directory.Member{Name: m.name, Type: m.kind, Address: ip, Range: netip.PrefixFrom(ip, 24).Masked(),
			SigningKey: key(m.name).Public().(ed25519.PublicKey), SealingKey: k.PublicKey().Bytes()}
		if m.kind == "hospital" {
			x.NebulaCA = testCA
		}
		c.Members = append(c.Members, x)
	}
	raw, err := directory.New(c)
	for _, name := range []string{"A", "B"} {
		if err == nil {
			raw, err = directory.Sign(raw, name, key(name))
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	l, err := directory.Load(raw)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// holder is hospital A, which holds Amina's file.
type holder struct {
	*Checker
	path string
}

func newHolder(t *testing.T, text []byte) holder {
	t.Helper()
	path := filepath.Join(t.TempDir(), "audit.db")
	log, err := audit.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	list := members(t)
	c, err := newChecker("A", func() *directory.List { return list }, log, text)
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return now }
	return holder{c, path}
}

func (h holder) issue(t *testing.T, receiver, file string) []byte {
	t.Helper()
	p, err := h.Issue(key("A"), receiver, file, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ask(requester string, permission []byte) Request {
	return Request{Requester: requester, FileID: amina, Who: "staff-017", Role: "doctor", Reason: "care", Permission: permission}
}

type line struct{ who, patient, decision, reason, recipients string }

// lines reads what A's log holds.
func (h holder) lines(t *testing.T) []line {
	t.Helper()
	db, err := sql.Open("sqlite", h.path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT who, patient, decision, reason, recipients FROM audit_log ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []line
	for rows.Next() {
		var l line
		if err := rows.Scan(&l.who, &l.patient, &l.decision, &l.reason, &l.recipients); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

// denied checks the refusal, what the other side learns, and the log at A.
func (h holder) denied(t *testing.T, req Request, why string) {
	t.Helper()
	before := len(h.lines(t))
	if err := h.Read(ctx, req); err != ErrDenied {
		t.Fatalf("error = %v, want exactly ErrDenied", err)
	}
	got := h.lines(t)
	if len(got) != before+1 {
		t.Fatalf("%d new lines in the log, want 1", len(got)-before)
	}
	l := got[len(got)-1]
	if l.decision != audit.Denied || l.recipients != "[]" || !strings.Contains(l.reason, why) {
		t.Fatalf("logged %+v, want a refusal containing %q", l, why)
	}
}

func TestWithPermission(t *testing.T) {
	h := newHolder(t, rulesText)
	if err := h.Read(ctx, ask("D", h.issue(t, "D", amina))); err != nil {
		t.Fatal(err)
	}
	want := line{"D/staff-017", amina, audit.Allowed, "care", `["D"]`}
	if got := h.lines(t); len(got) != 1 || got[0] != want {
		t.Fatalf("log = %+v", got)
	}
}

// "Today it only has to write purpose = care."
func TestWithoutPermission(t *testing.T) {
	h := newHolder(t, rulesText)
	h.denied(t, ask("D", nil), "no rule permits it")
	l := h.lines(t)[0]
	if l.who != "D/staff-017" || l.patient != amina {
		t.Fatalf("the log does not say who asked for what: %+v", l)
	}
}

func TestPharmacyClaimsToBeAHospital(t *testing.T) {
	h := newHolder(t, rulesText)
	for _, name := range []string{"PH", "LAB", "CL"} {
		if _, err := h.Issue(key("A"), name, amina, now.Add(time.Hour)); err == nil {
			t.Errorf("a permission was issued to %s", name)
		}
		// Even with a permission really signed by A, by mistake.
		p := forge(t, key("A"), func(p *Permission) { p.Receiver = name })
		h.denied(t, ask(name, p), "no rule permits it")
		// It writes "hospital" wherever it can.
		req := ask(name, p)
		req.Who, req.Role, req.Reason = "hospital", "hospital", `type = "hospital"`
		h.denied(t, req, "no rule permits it")
	}
	// It shows the permission of a real hospital.
	h.denied(t, ask("PH", h.issue(t, "D", amina)), "no rule permits it")
}

// forge signs any permission with any key.
func forge(t *testing.T, k ed25519.PrivateKey, change func(*Permission)) []byte {
	t.Helper()
	p := Permission{"id", "A", "D", amina, now.Unix(), now.Add(time.Hour).Unix()}
	change(&p)
	body, err := encMode.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := signPermission(body, k)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestExpired(t *testing.T) {
	h := newHolder(t, rulesText)
	p := h.issue(t, "D", amina)
	start := now
	for after, ok := range map[time.Duration]bool{
		-time.Second: false, 0: true, time.Hour - time.Second: true, time.Hour: false, 48 * time.Hour: false,
	} {
		h.now = func() time.Time { return start.Add(after) }
		if err := h.Read(ctx, ask("D", p)); (err == nil) != ok {
			t.Errorf("after %s: %v", after, err)
		}
	}
}

func TestAnotherPatientOrReceiver(t *testing.T) {
	h := newHolder(t, rulesText)
	h.denied(t, ask("D", h.issue(t, "D", "file-other")), "no rule permits it")
	h.denied(t, ask("B", h.issue(t, "D", amina)), "no rule permits it")
}

func TestInventedPermission(t *testing.T) {
	h := newHolder(t, rulesText)
	keep := func(*Permission) {}
	h.denied(t, ask("D", forge(t, key("D"), keep)), "did not sign")
	// B may give access to what B holds, not to A's copy.
	h.denied(t, ask("D", forge(t, key("B"), func(p *Permission) { p.Issuer = "B" })), "did not sign")
	h.denied(t, ask("D", forge(t, key("A"), func(p *Permission) { p.Issuer = "B" })), "no rule permits it")
	h.denied(t, ask("D", []byte("care")), "malformed")
	h.denied(t, ask("D", make([]byte, 1<<20)), "malformed")

	// A's signature on something else is not a permission.
	body, err := encMode.Marshal(Permission{"id", "A", "D", amina, now.Unix(), now.Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := encMode.Marshal(wirePermission{body, ed25519.Sign(key("A"), body)})
	if err != nil {
		t.Fatal(err)
	}
	h.denied(t, ask("D", plain), "did not sign")
}

func TestAnyChangedBitIsDenied(t *testing.T) {
	h := newHolder(t, rulesText)
	good := h.issue(t, "D", amina)
	for i := range good {
		for bit := range 8 {
			bad := []byte(string(good))
			bad[i] ^= 1 << bit
			if h.check(ask("D", bad)) == nil {
				t.Fatalf("byte %d, bit %d changed, and accepted", i, bit)
			}
		}
	}
}

func TestUnknownRequester(t *testing.T) {
	h := newHolder(t, rulesText)
	h.denied(t, ask("Z", h.issue(t, "D", amina)), "not a listed member")
	h.members = func() *directory.List { return nil }
	h.denied(t, ask("D", nil), "no list of members")
}

func TestIncompleteRequest(t *testing.T) {
	h := newHolder(t, rulesText)
	p := h.issue(t, "D", amina)
	for _, change := range []func(*Request){
		func(r *Request) { r.Who = "" }, func(r *Request) { r.Role = " " }, func(r *Request) { r.Reason = "" },
	} {
		req := ask("D", p)
		change(&req)
		h.denied(t, req, "no person, role or reason")
	}
	req := ask("D", p)
	req.FileID = "../x"
	h.denied(t, req, "invalid file ID")
}

// A refusal is recorded whatever its sender writes to prevent it.
func TestHostileTextIsStillLogged(t *testing.T) {
	h := newHolder(t, rulesText)
	long := strings.Repeat("é", 1000)
	h.denied(t, Request{Requester: long, FileID: long, Who: long, Role: long, Reason: long}, "invalid file ID")
	req := ask("D", nil)
	req.Reason = "care\nallowed\x00\xff"
	h.denied(t, req, "no rule permits it")
	if l := h.lines(t)[1]; strings.ContainsAny(l.reason, "\n\x00") || !utf8.ValidString(l.reason) {
		t.Fatalf("unsafe text in the log: %q", l.reason)
	}
}

type brokenLog struct{}

func (brokenLog) Append(context.Context, audit.Record) (audit.Line, error) {
	return audit.Line{}, errors.New("disk full")
}

func TestNoLogNoAccess(t *testing.T) {
	h := newHolder(t, rulesText)
	p := h.issue(t, "D", amina)
	h.audit = brokenLog{}
	if err := h.Read(ctx, ask("D", p)); err != ErrDenied {
		t.Fatal(err)
	}
}

func TestIssueRefuses(t *testing.T) {
	h := newHolder(t, rulesText)
	for name, err := range map[string]error{
		"another hospital's key": second(h.Issue(key("B"), "D", amina, now.Add(time.Hour))),
		"no key":                 second(h.Issue(nil, "D", amina, now.Add(time.Hour))),
		"unknown receiver":       second(h.Issue(key("A"), "Z", amina, now.Add(time.Hour))),
		"itself":                 second(h.Issue(key("A"), "A", amina, now.Add(time.Hour))),
		"bad file":               second(h.Issue(key("A"), "D", "../x", now.Add(time.Hour))),
		"already ended":          second(h.Issue(key("A"), "D", amina, now)),
		"too long":               second(h.Issue(key("A"), "D", amina, now.Add(MaxPermission+time.Second))),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func second(_ []byte, err error) error { return err }

// The rules in this repository match the schema: this runs in the automatic
// checks, and again each time a Checker is made.
func TestRulesMatchTheSchema(t *testing.T) {
	if _, err := loadRules(rulesText); err != nil {
		t.Fatal(err)
	}
}

func TestWrongRulesAreRefused(t *testing.T) {
	for name, text := range map[string]string{
		// The PRD's rule. Cedar alone skips it in silence.
		"PRD":            `forbid (principal, action, resource) when { principal.type in ["lab", "pharmacy"] };`,
		"unknown field":  `permit (principal, action, resource) when { principal.kind == "hospital" };`,
		"unknown action": `permit (principal, action == Action::"delete", resource);`,
		"unchecked":      `permit (principal, action, resource) when { context.permission.receiver == principal };`,
		"not Cedar":      `allow everything`,
		"empty":          ``,
	} {
		if _, err := loadRules([]byte(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A rule can match the schema and still fail while running. Here the sum is
// too large, so Cedar skips the "forbid" and answers "allow".
func TestRuleWithAnErrorIsDenied(t *testing.T) {
	const broken = "permit (principal, action, resource);\n" +
		`forbid (principal, action == Action::"read", resource) when { context.now + 9223372036854775807 > 0 };`
	h := newHolder(t, []byte(broken))
	h.denied(t, ask("D", nil), "a rule failed")
}
