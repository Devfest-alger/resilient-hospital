package access

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/cedar-policy/cedar-go"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

// ErrDenied is the only answer to a refused request. The reason is in the audit
// log: telling it to the other side would say whether the patient exists.
var ErrDenied = errors.New("access: denied")

// Auditor is the audit log of this hospital.
type Auditor interface {
	Append(ctx context.Context, r audit.Record) (audit.Line, error)
}

// Request is what another hospital asks. It holds no member type: whatever a
// requester says about itself counts for nothing.
type Request struct {
	// Requester must come from the authenticated connection, never from the
	// message.
	Requester  string
	FileID     string
	Who, Role  string // the person, as the requester names them
	Reason     string // required
	Permission []byte // as Issue made it, or nil
}

// Checker decides for the hospital that holds the files.
type Checker struct {
	self    string
	rules   *rules
	members func() *directory.List
	audit   Auditor
	now     func() time.Time
}

// New makes the checker of the hospital called self. members returns the
// signed list in force, or nil if there is none. It fails if a rule is wrong.
func New(self string, members func() *directory.List, log Auditor) (*Checker, error) {
	return newChecker(self, members, log, rulesText)
}

func newChecker(self string, members func() *directory.List, log Auditor, text []byte) (*Checker, error) {
	if self == "" || members == nil || log == nil {
		return nil, errors.New("access: hospital name, members and audit log are required")
	}
	r, err := loadRules(text)
	if err != nil {
		return nil, err
	}
	return &Checker{self, r, members, log, time.Now}, nil
}

// Read returns nil if the requester may read the file, and ErrDenied
// otherwise. Both are recorded first. If that fails, the answer is ErrDenied.
func (c *Checker) Read(ctx context.Context, req Request) error {
	refusal := c.check(req)
	if err := c.record(ctx, "read", req, refusal); err != nil || refusal != nil {
		return ErrDenied
	}
	return nil
}

// record writes the answer to a request in the audit log.
func (c *Checker) record(ctx context.Context, action string, req Request, refusal error) error {
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "no reason given"
	}
	record := audit.Record{
		Who:      field(req.Requester + "/" + req.Who),
		Role:     field("remote: " + req.Role),
		Patient:  field(req.FileID),
		Action:   action,
		Decision: audit.Allowed,
		Reason:   field(reason),
	}
	if refusal != nil {
		record.Decision = audit.Denied
		// Our reason first: a long text from the requester cannot push it out.
		record.Reason = field("refused: " + refusal.Error() + "; stated: " + reason)
	} else {
		record.Recipients = []string{field(req.Requester)}
	}
	_, err := c.audit.Append(ctx, record)
	if err != nil {
		slog.Error("access: cannot record, so denied", "error", err)
	}
	return err
}

// check returns why the request is refused, or nil.
func (c *Checker) check(req Request) error {
	list, entities, requester, file, err := c.identify(req)
	if err != nil {
		return err
	}
	facts := cedar.RecordMap{"now": cedar.Long(c.now().Unix())}
	if len(req.Permission) > 0 {
		pub, ok := list.SigningKey(c.self)
		if !ok {
			return errors.New("this hospital is not in the list of members")
		}
		p, err := openPermission(req.Permission, pub)
		if err != nil {
			return err
		}
		facts["permission"] = cedar.NewRecord(cedar.RecordMap{
			"issuer":     memberUID(p.Issuer),
			"receiver":   memberUID(p.Receiver),
			"file":       fileUID(p.FileID),
			"issued_at":  cedar.Long(p.IssuedAt),
			"expires_at": cedar.Long(p.ExpiresAt),
		})
	}
	return c.rules.allows(entities, cedar.Request{
		Principal: requester,
		Action:    cedar.NewEntityUID("Action", "read"),
		Resource:  file,
		Context:   cedar.NewRecord(facts),
	})
}

// identify checks the form of a request, and looks up what the rules need to
// know about the requester and the file.
func (c *Checker) identify(req Request) (list *directory.List, entities cedar.EntityMap, requester, file cedar.EntityUID, err error) {
	if strings.TrimSpace(req.Who) == "" || strings.TrimSpace(req.Role) == "" || strings.TrimSpace(req.Reason) == "" {
		return nil, nil, requester, file, errors.New("no person, role or reason given")
	}
	if !fileID.MatchString(req.FileID) {
		return nil, nil, requester, file, errors.New("invalid file ID")
	}
	list = c.members()
	if list == nil {
		return nil, nil, requester, file, errors.New("there is no list of members")
	}
	m, ok := list.Member(req.Requester)
	if !ok {
		return nil, nil, requester, file, errors.New("the requester is not a listed member")
	}

	requester, file = memberUID(m.Name), fileUID(req.FileID)
	entities = cedar.EntityMap{}
	entities[requester] = cedar.Entity{UID: requester, Attributes: cedar.NewRecord(cedar.RecordMap{"type": cedar.String(m.Type)})}
	entities[file] = cedar.Entity{UID: file, Attributes: cedar.NewRecord(cedar.RecordMap{"holder": memberUID(c.self)})}
	return list, entities, requester, file, nil
}

func memberUID(name string) cedar.EntityUID { return cedar.NewEntityUID("Member", cedar.String(name)) }
func fileUID(id string) cedar.EntityUID     { return cedar.NewEntityUID("File", cedar.String(id)) }

// field makes a text from outside fit the audit log, which refuses long ones.
// A refusal must not go unrecorded because its sender wrote too much.
func field(s string) string {
	const max = 256 // bytes, as in package audit
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > max {
		s = s[:max]
	}
	return strings.ToValidUTF8(s, "")
}
