package feed

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestAppend(t *testing.T) {
	ctx := context.Background()
	m := newNode(t, "maternity")
	for i := int64(1); i <= 3; i++ {
		e, err := m.log.Write(ctx, Draft{
			Type: "request.created", By: "staff-017", Subject: "req-1",
			To:   []string{"laboratory", "laboratory"},
			Data: json.RawMessage(`{ "kind" : "lab" }`),
		})
		if err != nil {
			t.Fatal(err)
		}
		if e.Seq != i {
			t.Errorf("seq = %d, want %d", e.Seq, i)
		}
		if !slices.Equal(e.To, []string{"laboratory", "gateway"}) {
			t.Errorf("to = %v, want laboratory and the gateway once each", e.To)
		}
		if string(e.Data) != `{"kind":"lab"}` {
			t.Errorf("data = %s", e.Data)
		}
		if e.Source != m.log.Source() || !strings.HasPrefix(e.Source, "A.maternity.") {
			t.Errorf("source = %q", e.Source)
		}
	}
	got, err := m.log.Events(ctx, 0, 10)
	if err != nil || len(got) != 3 {
		t.Fatalf("Events = %d, %v", len(got), err)
	}
}

func TestAppendRefuses(t *testing.T) {
	m := newNode(t, "maternity")
	good := Draft{Type: "care.note", By: "staff-017", Subject: "patient-1"}
	for name, change := range map[string]func(*Draft){
		"no type":           func(d *Draft) { d.Type = "" },
		"type without kind": func(d *Draft) { d.Type = "note" },
		"no author":         func(d *Draft) { d.By = "" },
		"no subject":        func(d *Draft) { d.Subject = "" },
		"unknown recipient": func(d *Draft) { d.To = []string{"kitchen"} },
		"data not JSON":     func(d *Draft) { d.Data = json.RawMessage(`{`) },
		"data not object":   func(d *Draft) { d.Data = json.RawMessage(`[1]`) },
		"data too big":      func(d *Draft) { d.Data = json.RawMessage(`{"x":"` + strings.Repeat("a", MaxData) + `"}`) },
	} {
		d := good
		change(&d)
		if _, err := m.log.Write(context.Background(), d); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := m.log.Write(context.Background(), good); err != nil {
		t.Fatal(err)
	}
}

// The event and the change it causes are saved together or not at all.
func TestAppendRollsBackWithItsChange(t *testing.T) {
	ctx := context.Background()
	m := newNode(t, "maternity")
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.log.Append(ctx, tx, Draft{Type: "care.note", By: "staff-017", Subject: "p"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO no_such_table VALUES (1)`); err == nil {
		t.Fatal("the change should fail")
	}
	tx.Rollback()
	e, err := m.log.Write(ctx, Draft{Type: "care.note", By: "staff-017", Subject: "p"})
	if err != nil || e.Seq != 1 {
		t.Fatalf("after rollback: seq %d, %v; want 1", e.Seq, err)
	}
}

func TestOpenLog(t *testing.T) {
	ctx := context.Background()
	m := newNode(t, "maternity")
	again, err := OpenLog(ctx, m.db, "A", "maternity", nil)
	if err != nil || again.Source() != m.log.Source() {
		t.Fatalf("reopen: %v, %v; want the same life", again, err)
	}
	if _, err := OpenLog(ctx, m.db, "A", "pharmacy", nil); err == nil {
		t.Fatal("a pharmacy opened the maternity's database")
	}
	if _, err := OpenLog(ctx, m.db, "B", "maternity", nil); err == nil {
		t.Fatal("hospital B opened hospital A's database")
	}
}

func TestParseSource(t *testing.T) {
	if h, n, life, err := ParseSource("A.maternity.7"); err != nil || h != "A" || n != "maternity" || life != 7 {
		t.Fatalf("ParseSource = %s %s %d %v", h, n, life, err)
	}
	for _, bad := range []string{"", "A.maternity", "A.maternity.0", "A.maternity.-1", "A.maternity.07", "A.maternity.x", "A..1", "A.b.c.1"} {
		if _, _, _, err := ParseSource(bad); err == nil {
			t.Errorf("ParseSource(%q) accepted", bad)
		}
	}
}

// A reader receives only what is addressed to it, and next jumps over the
// rest.
func TestPageForReader(t *testing.T) {
	ctx := context.Background()
	m := newNode(t, "maternity")
	m.write(t, 1, "pharmacy")   // 1
	m.write(t, 2, "laboratory") // 2, 3
	m.write(t, 1, "pharmacy")   // 4
	m.write(t, 2, "laboratory") // 5, 6

	page, err := m.log.Page(ctx, "pharmacy", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	for _, e := range page.Events {
		seqs = append(seqs, e.Seq)
	}
	if !slices.Equal(seqs, []int64{1, 4}) || page.Next != 6 {
		t.Fatalf("pharmacy got %v next %d, want [1 4] next 6", seqs, page.Next)
	}
	gw, err := m.log.Page(ctx, "gateway", 0, 10)
	if err != nil || len(gw.Events) != 6 {
		t.Fatalf("gateway got %d events, %v; want all 6", len(gw.Events), err)
	}
	limited, err := m.log.Page(ctx, "gateway", 0, 2)
	if err != nil || len(limited.Events) != 2 || limited.Next != 2 {
		t.Fatalf("limited page: %d events next %d, %v", len(limited.Events), limited.Next, err)
	}
	if _, err := m.log.Page(ctx, "pharmacy", 7, 10); !errors.Is(err, errBeyond) {
		t.Fatalf("after past the end: %v", err)
	}
}

// Asking after=N tells the owner that N was received; it never goes back.
func TestPageRecordsReceipt(t *testing.T) {
	ctx := context.Background()
	m := newNode(t, "maternity")
	m.write(t, 5, "pharmacy")
	for _, after := range []int64{0, 3, 1} {
		if _, err := m.log.Page(ctx, "pharmacy", after, 10); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := m.log.Acked(ctx, "pharmacy"); err != nil || got != 3 {
		t.Fatalf("Acked = %d, %v; want 3", got, err)
	}
	if got, _ := m.log.Acked(ctx, "laboratory"); got != 0 {
		t.Fatalf("laboratory acked %d without asking", got)
	}
}

func TestServerRequests(t *testing.T) {
	m, p := newNode(t, "maternity"), newNode(t, "pharmacy")
	m.write(t, 2, "pharmacy")
	s := &Server{Log: m.log, Names: map[string]string{p.fp: "pharmacy"}}
	asPharmacy := &tls.ConnectionState{PeerCertificates: []*x509.Certificate{p.cert.Leaf}}
	stranger := newNode(t, "pharmacy")
	asStranger := &tls.ConnectionState{PeerCertificates: []*x509.Certificate{stranger.cert.Leaf}}

	for _, tt := range []struct {
		name, target string
		tls          *tls.ConnectionState
		code         int
	}{
		{"pinned reader", "/feed?after=0", asPharmacy, 200},
		{"no TLS", "/feed?after=0", nil, 403},
		{"unknown key", "/feed?after=0", asStranger, 403},
		{"no after", "/feed", asPharmacy, 400},
		{"negative after", "/feed?after=-1", asPharmacy, 400},
		{"word after", "/feed?after=x", asPharmacy, 400},
		{"after past the end", "/feed?after=3", asPharmacy, 400},
		{"copy on a department", "/copy?after=0", asPharmacy, 404},
	} {
		r := httptest.NewRequest(http.MethodGet, tt.target, nil)
		r.TLS = tt.tls
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != tt.code {
			t.Errorf("%s: %d, want %d", tt.name, w.Code, tt.code)
		}
	}
}

// A reader that still follows an older life gets an empty page with the new
// source, and its receipt is not recorded.
func TestServerAnswersNewLife(t *testing.T) {
	m, p := newNode(t, "maternity"), newNode(t, "pharmacy")
	m.write(t, 2, "pharmacy")
	s := &Server{Log: m.log, Names: map[string]string{p.fp: "pharmacy"}}
	r := httptest.NewRequest(http.MethodGet, "/feed?after=1&source=A.maternity.1", nil)
	r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{p.cert.Leaf}}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	var page Page
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Source != m.log.Source() || len(page.Events) != 0 || page.Next != 0 {
		t.Fatalf("page = %+v", page)
	}
	if got, _ := m.log.Acked(context.Background(), "pharmacy"); got != 0 {
		t.Fatalf("recorded a receipt from another life: %d", got)
	}
}
