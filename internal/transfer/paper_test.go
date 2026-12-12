package transfer

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Devfest-alger/resilient-hospital/internal/audit"
	"github.com/Devfest-alger/resilient-hospital/internal/hospital"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
)

// printedFiles stands for the shared file: two entries of 4,600 bytes, as a
// sealed access and transfer are. The real checks are shared's (paper_test).
type printedFiles struct {
	mu        sync.Mutex
	submitted [][]byte
}

var entryA, entryB = random(4535), random(4615)

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func (p *printedFiles) PaperEntries(_ context.Context, file, peer string) ([][]byte, error) {
	if file != "f-1" || peer != "B" {
		return nil, shared.ErrNoPaper
	}
	return [][]byte{entryA, entryB}, nil
}

func (p *printedFiles) ReadPaper(_ context.Context, raw []byte) (shared.PaperView, error) {
	switch {
	case bytes.Equal(raw, entryA):
		return shared.PaperView{EntryID: "e-a", Type: "access_grant", SignedBy: "A", Readable: true, Here: "new"}, nil
	case bytes.Equal(raw, entryB):
		return shared.PaperView{EntryID: "e-b", Type: "transfer", SignedBy: "A", Readable: true, Here: "new"}, nil
	}
	return shared.PaperView{}, shared.ErrNotEntry
}

func (p *printedFiles) SubmitPaper(_ context.Context, entries [][]byte) ([]shared.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []shared.Result
	for _, e := range entries {
		p.submitted = append(p.submitted, e)
		out = append(out, shared.Result{EntryID: "e", Decision: rules.Decision{Answer: shared.Waiting}})
	}
	return out, nil
}

// #46 through the routes: the codes appear once the director confirmed, a
// doctor of B reads and submits them, a nurse reads but cannot submit, and
// changed or missing codes are refused. Every step is audited.
func TestThePaperThroughTheRoutes(t *testing.T) {
	f := &files{access: map[string][]string{"f-1": {"A"}}}
	a, b := realHospital(t, "A", f), realHospital(t, "B", f)
	pf := &printedFiles{}
	a.Service.Printed, b.Service.Printed = pf, pf
	seen := &heard{}
	a.Service.Audit, b.Service.Audit = heardAt{a.Service.Audit, seen, "A"}, heardAt{b.Service.Audit, seen, "B"}
	p, err := a.node.Hospital.Register(t.Context(), "admin-001",
		hospital.Identity{NameFR: "Invented Patient", Sex: "F", BirthYear: 1992, NIN: "109920000000000042", As: "admission"})
	if err != nil {
		t.Fatal(err)
	}
	doctorA, directorA := a.as(t, "doctor-1"), a.as(t, "director-1")
	doctorB, nurseB, directorB := b.as(t, "doctor-1"), b.as(t, "nurse-1"), b.as(t, "director-1")
	_, out := doctorA.call("POST", "/api/transfers", map[string]any{"patient": p.ID, "to": "B", "reason": "Invented", "condition": "Invented", "needs": "", "urgency": "life_threatening"})
	id := out["data"].(map[string]any)["id"].(string)
	if status, _ := doctorA.call("GET", "/api/transfers/out/"+id+"/paper", nil); status != http.StatusConflict {
		t.Fatalf("codes before confirmation: %d", status)
	}
	// The network is dead: the doctor records why the transfer goes on.
	if status, out := doctorA.call("POST", "/api/transfers/out/"+id+"/phone", map[string]any{"emergency": "Invented: no line, bleeding"}); status != http.StatusOK {
		t.Fatalf("phone: %d %v", status, out)
	}
	if status, out := directorA.call("POST", "/api/transfers/out/"+id+"/confirm", nil); status != http.StatusOK {
		t.Fatalf("confirm: %d %v", status, out)
	}
	status, out := doctorA.call("GET", "/api/transfers/out/"+id+"/paper", nil)
	if status != http.StatusOK {
		t.Fatalf("paper: %d %v", status, out)
	}
	var entries [][]string
	for _, e := range out["data"].([]any) {
		var codes []string
		for _, c := range e.(map[string]any)["codes"].([]any) {
			codes = append(codes, c.(string))
		}
		entries = append(entries, codes)
	}
	if len(entries) != 2 || len(entries[0]) < 2 || !strings.HasPrefix(entries[0][0], "HP:") {
		t.Fatalf("codes: %v", entries)
	}

	body := map[string]any{"entries": entries}
	if status, _ := directorB.call("POST", "/api/paper/read", body); status != http.StatusForbidden {
		t.Fatalf("the director read the codes: %d", status)
	}
	if status, out := nurseB.call("POST", "/api/paper/read", body); status != http.StatusOK ||
		out["data"].([]any)[0].(map[string]any)["signed_by"] != "A" {
		t.Fatalf("nurse reads: %d %v", status, out)
	}
	if status, _ := nurseB.call("POST", "/api/paper/submit", body); status != http.StatusForbidden {
		t.Fatalf("a nurse submitted: %d", status)
	}
	changed := []byte(entries[1][0])
	changed[50] ^= 1
	for name, bad := range map[string][][]string{
		"a changed code":  {entries[0], {string(changed), entries[1][1]}},
		"a missing code":  {entries[0], entries[1][:1]},
		"another's entry": {{"HP:ABCDEF:1/1:" + strings.Repeat("0", 30)}},
		"nothing":         {},
	} {
		if status, out := doctorB.call("POST", "/api/paper/submit", map[string]any{"entries": bad}); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %v", name, status, out)
		}
	}
	if len(pf.submitted) != 0 {
		t.Fatal("refused codes were submitted")
	}
	// Scanned transfer first: submitted access first all the same.
	if status, out := doctorB.call("POST", "/api/paper/submit", map[string]any{"entries": [][]string{entries[1], entries[0]}}); status != http.StatusOK {
		t.Fatalf("submit: %d %v", status, out)
	}
	if len(pf.submitted) != 2 || !bytes.Equal(pf.submitted[0], entryA) || !bytes.Equal(pf.submitted[1], entryB) {
		t.Fatal("not submitted in order")
	}
	want := map[string]bool{"A transfer.paper doctor-1": false, "B paper.read nurse-1": false, "B paper.submit doctor-1": false}
	for _, k := range seen.lines() {
		if _, ok := want[k]; ok {
			want[k] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("not audited: %s", k)
		}
	}
}

// heard keeps the allowed audit lines, as "hospital action who".
type heard struct {
	mu  sync.Mutex
	all []string
}

func (h *heard) lines() []string { h.mu.Lock(); defer h.mu.Unlock(); return h.all }

type heardAt struct {
	hospital.Auditor
	h    *heard
	name string
}

func (a heardAt) Append(ctx context.Context, r audit.Record) (audit.Line, error) {
	if r.Decision == audit.Allowed {
		a.h.mu.Lock()
		a.h.all = append(a.h.all, a.name+" "+r.Action+" "+r.Who)
		a.h.mu.Unlock()
	}
	return a.Auditor.Append(ctx, r)
}
