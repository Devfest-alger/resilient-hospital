// Package demo loads the invented story of the demo into a running
// hospital, through the same API the screens use, as the people of the story:
// every feed event, permission check and audit line is real.
package demo

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/Devfest-alger/resilient-hospital/internal/config"
)

// Person is one invented member of staff.
type Person struct {
	ID    string   `yaml:"id"`
	Name  string   `yaml:"name"`
	Roles []string `yaml:"roles"` // role:department, such as nurse:maternity
}

// Step is one call of the API, made by one person on their department's node.
type Step struct {
	As   string         `yaml:"as"`
	Post string         `yaml:"post"`
	Body map[string]any `yaml:"body"`
	// Save keeps the id of the answer under this name. "{name}" in a later
	// step's path or body is replaced by it.
	Save string `yaml:"save"`
}

// Story is the invented data of a hospital.
type Story struct {
	Staff []Person `yaml:"staff"`
	Steps []Step   `yaml:"steps"`
}

// Account is a person created by the seed, with the password it was given.
type Account struct {
	ID, Name, Roles, Node, Password string
}

var (
	ref     = regexp.MustCompile(`\{([a-z0-9-]+)\}`)
	staffID = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
)

// Parse reads and checks a story. Unknown fields are errors.
func Parse(raw []byte) (*Story, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var s Story
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("story: %w", err)
	}
	people := map[string]bool{}
	for _, p := range s.Staff {
		if !staffID.MatchString(p.ID) || people[p.ID] || strings.TrimSpace(p.Name) == "" || len(p.Roles) == 0 {
			return nil, fmt.Errorf("story: staff %q: needs a unique id, a name and a role", p.ID)
		}
		for _, r := range p.Roles {
			role, dept, ok := strings.Cut(r, ":")
			if !ok || role == "" || (dept != config.Gateway && !slices.Contains(config.Departments, dept)) {
				return nil, fmt.Errorf("story: staff %s: role %q is not role:department", p.ID, r)
			}
		}
		people[p.ID] = true
	}
	saved := map[string]bool{}
	for i, st := range s.Steps {
		if !people[st.As] {
			return nil, fmt.Errorf("story: step %d: unknown person %q", i+1, st.As)
		}
		if !strings.HasPrefix(st.Post, "/api/") {
			return nil, fmt.Errorf("story: step %d: %q is not an API call", i+1, st.Post)
		}
		text, _ := json.Marshal(st.Body)
		for _, m := range ref.FindAllStringSubmatch(st.Post+string(text), -1) {
			if !saved[m[1]] {
				return nil, fmt.Errorf("story: step %d uses {%s} before it is saved", i+1, m[1])
			}
		}
		if st.Save != "" {
			if saved[st.Save] {
				return nil, fmt.Errorf("story: step %d saves %q twice", i+1, st.Save)
			}
			saved[st.Save] = true
		}
	}
	return &s, nil
}

// department is where a person works first: their steps run on that node.
func (p Person) department() string {
	_, dept, _ := strings.Cut(p.Roles[0], ":")
	return dept
}

// Seeder loads a story into one hospital.
// Progress is saved before each write and after its confirmed response.
// Pending prevents replay of a write whose outcome was lost.
type Progress struct {
	Story                string
	Accounts             []Account
	StaffDone, StepsDone int
	Saved                map[string]string
	Pending              bool
}

// NewProgress creates stable credentials for one story before any API writes.
func NewProgress(story *Story) *Progress {
	raw, _ := json.Marshal(story)
	p := &Progress{Story: fmt.Sprintf("%x", sha256.Sum256(raw)), Saved: map[string]string{}}
	for _, person := range story.Staff {
		p.Accounts = append(p.Accounts, Account{person.ID, person.Name, strings.Join(person.Roles, " "), person.department(), Password()})
	}
	return p
}

type Seeder struct {
	Progress *Progress
	Save     func(*Progress) error

	// Node gives the screens' address of the node running a department, or
	// of the gateway.
	Node func(department string) string
	// Client trusts the hospital's screen certificates.
	Client *http.Client
	// Admin and AdminPassword are the hospital's first administrator.
	Admin, AdminPassword string
	// Wait is how long data may take to reach another node. Default 30 s.
	Wait time.Duration
}

// Password returns a new random password for an invented person.
func Password() string { return rand.Text() }

// Seed creates the story's staff on the gateway, waits until each account has
// reached its department, then makes every step as its person.
func (s *Seeder) Seed(ctx context.Context, story *Story) ([]Account, error) {
	if s.Wait == 0 {
		s.Wait = 30 * time.Second
	}
	admin, err := s.signIn(ctx, config.Gateway, s.Admin, s.AdminPassword, 1)
	if err != nil {
		return nil, fmt.Errorf("administrator: %w", err)
	}
	p := s.Progress
	if p == nil {
		p = NewProgress(story)
	}
	raw, err := json.Marshal(story)
	if err != nil {
		return nil, err
	}
	if p.Story != fmt.Sprintf("%x", sha256.Sum256(raw)) || len(p.Accounts) != len(story.Staff) || p.Saved == nil ||
		p.StaffDone < 0 || p.StaffDone > len(story.Staff) || p.StepsDone < 0 || p.StepsDone > len(story.Steps) {
		return nil, errors.New("demo progress does not match this story")
	}
	if p.Pending {
		return nil, errors.New("a previous seed write has an unknown outcome: reset this synthetic demo before seeding again")
	}
	save := func() error {
		if s.Save != nil {
			return s.Save(p)
		}
		return nil
	}
	passwords := map[string]string{}
	for _, account := range p.Accounts {
		passwords[account.ID] = account.Password
	}
	for index, person := range story.Staff {
		if index < p.StaffDone {
			continue
		}
		pw := passwords[person.ID]
		roles := []map[string]string{}
		for _, r := range person.Roles {
			role, dept, _ := strings.Cut(r, ":")
			roles = append(roles, map[string]string{"role": role, "department": dept})
		}
		body := map[string]any{"id": person.ID, "name": person.Name, "password": pw, "roles": roles}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p.Pending = true
		if err := save(); err != nil {
			return nil, err
		}
		if _, err := s.call(ctx, admin, config.Gateway, "/api/staff", body); err != nil {
			return nil, fmt.Errorf("staff %s: %w", person.ID, err)
		}
		p.StaffDone++
		p.Pending = false
		if err := save(); err != nil {
			return nil, err
		}
	}

	sessions := map[string]*http.Client{}
	people := map[string]Person{}
	for _, p := range story.Staff {
		people[p.ID] = p
	}
	saved := p.Saved
	for i, st := range story.Steps {
		if i < p.StepsDone {
			continue
		}
		person := people[st.As]
		c, ok := sessions[person.ID]
		if !ok {
			// Five wrong tries lock an account for five minutes, and an
			// account that has not arrived yet counts as wrong: wait first,
			// then try at most four times.
			if c, err = s.signIn(ctx, person.department(), person.ID, passwords[person.ID], 4); err != nil {
				return nil, fmt.Errorf("%s on %s: %w", person.ID, person.department(), err)
			}
			sessions[person.ID] = c
		}
		path, body, err := fill(st, saved)
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i+1, err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p.Pending = true
		if err := save(); err != nil {
			return nil, err
		}
		id, err := s.retry(ctx, func() (string, error) { return s.call(ctx, c, person.department(), path, body) })
		if err != nil {
			return nil, fmt.Errorf("step %d, %s %s: %w", i+1, st.As, path, err)
		}
		if st.Save != "" {
			saved[st.Save] = id
		}
		p.StepsDone++
		p.Pending = false
		if err := save(); err != nil {
			return nil, err
		}
	}
	return p.Accounts, nil
}

// fill replaces "{name}" by saved ids in a step's path and body.
func fill(st Step, saved map[string]string) (string, any, error) {
	var missing error
	replace := func(text string) string {
		return ref.ReplaceAllStringFunc(text, func(m string) string {
			id, ok := saved[m[1:len(m)-1]]
			if !ok {
				missing = fmt.Errorf("nothing saved as %s", m)
			}
			return id
		})
	}
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			return replace(v)
		case map[string]any:
			out := map[string]any{}
			for k, x := range v {
				out[k] = walk(x)
			}
			return out
		case []any:
			out := make([]any, len(v))
			for i, x := range v {
				out[i] = walk(x)
			}
			return out
		default:
			return v
		}
	}
	body := walk(map[string]any(st.Body))
	if st.Body == nil {
		body = map[string]any{}
	}
	return replace(st.Post), body, missing
}

// retry repeats a step while the data it needs is still on its way from
// another node, for at most Wait.
func (s *Seeder) retry(ctx context.Context, do func() (string, error)) (string, error) {
	deadline := time.Now().Add(s.Wait)
	for {
		id, err := do()
		var refused *apiError
		if err == nil || !errors.As(err, &refused) || refused.status >= 500 || time.Now().After(deadline) {
			return id, err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (s *Seeder) signIn(ctx context.Context, dept, id, password string, tries int) (*http.Client, error) {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Transport: s.Client.Transport, Timeout: 30 * time.Second, Jar: jar}
	var err error
	for i := 0; i < tries; i++ {
		if tries > 1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(2*(i+1)) * time.Second):
			}
		}
		if _, err = s.call(ctx, c, dept, "/api/session", map[string]string{"id": id, "password": password}); err == nil {
			return c, nil
		}
	}
	return nil, err
}

type apiError struct {
	status        int
	code, message string
}

func (e *apiError) Error() string { return fmt.Sprintf("%d %s: %s", e.status, e.code, e.message) }

// call posts body and returns the id of the answer's data, if it has one.
func (s *Seeder) call(ctx context.Context, c *http.Client, dept, path string, body any) (string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.Node(dept), "/")+path, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var answer struct {
		Data  json.RawMessage `json:"data"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	text, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(text, &answer); err != nil {
		return "", &apiError{resp.StatusCode, "not_json", string(text)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if answer.Error == nil {
			return "", &apiError{resp.StatusCode, "http_error", "request refused"}
		}
	}
	if answer.Error != nil {
		return "", &apiError{resp.StatusCode, answer.Error.Code, answer.Error.Message}
	}
	var withID struct {
		ID string `json:"id"`
	}
	json.Unmarshal(answer.Data, &withID) // not every answer has one
	return withID.ID, nil
}
