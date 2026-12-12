package shared

import (
	"crypto/hpke"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
	"github.com/Devfest-alger/resilient-hospital/internal/paper"
)

// printed is A cut off from everyone: it gives B access and writes the
// transfer, both wait, and it prints them as the two codes of the form.
func printed(t *testing.T, l *ledger, a *Files) (file string, codes [][]string) {
	t.Helper()
	file = opened(t, a)
	l.down.Store(true)
	waiting(t)(a.Grant(t.Context(), file, "director-1", "B"))
	waiting(t)(a.Share(t.Context(), file, "director-1", "transfer", "Transfer to hospital B. Invented reason.", nil, nil))
	raw, err := a.PaperEntries(t.Context(), file, "B")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range raw {
		parts, err := paper.Parts(r)
		if err != nil {
			t.Fatal(err)
		}
		codes = append(codes, parts)
	}
	return file, codes
}

func scanned(t *testing.T, codes [][]string) [][]byte {
	t.Helper()
	var out [][]byte
	for _, c := range codes {
		raw, err := paper.Join(c)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, raw)
	}
	return out
}

// #46: A cut off from everyone; B scans and sees "Signed by hospital A",
// and reads what is locked for it. C, to which the access is not given,
// learns who and when, nothing of it.
func TestBScansWhatASigned(t *testing.T) {
	l, h := network(t)
	_, codes := printed(t, l, h["A"])
	if len(codes) != 2 || !strings.HasPrefix(codes[0][0], paper.PartPrefix) {
		t.Fatalf("codes: %d", len(codes))
	}
	raw := scanned(t, codes)
	grant, err := h["B"].ReadPaper(t.Context(), raw[0])
	if err != nil || grant.SignedBy != "A" || grant.Type != "access_grant" || !grant.Readable || grant.Keys == 0 || grant.Here != "new" {
		t.Fatalf("the access at B: %+v %v", grant, err)
	}
	transfer, err := h["B"].ReadPaper(t.Context(), raw[1])
	if err != nil || transfer.SignedBy != "A" || transfer.Author != "director-1" || !strings.Contains(transfer.Text, "Invented reason") {
		t.Fatalf("the transfer at B: %+v %v", transfer, err)
	}
	other, err := h["C"].ReadPaper(t.Context(), raw[0])
	if err != nil || other.Readable || other.Keys != 0 || other.Text != "" || other.SignedBy != "A" {
		t.Fatalf("B's access, read at C: %+v %v", other, err)
	}
	// The code itself: no name, no reason, in clear.
	for _, c := range slices.Concat(codes...) {
		for _, secret := range []string{"Invented", "INVENTED", "reason", "Patient"} {
			if strings.Contains(c, secret) {
				t.Fatalf("the code shows %q", secret)
			}
		}
	}
}

// A changed code, or an entry of a hospital not in our list, is refused.
func TestAChangedCodeOrStrangerIsRefused(t *testing.T) {
	l, h := network(t)
	_, codes := printed(t, l, h["A"])
	raw := scanned(t, codes)
	for i := range raw[1] {
		changed := append([]byte(nil), raw[1]...)
		changed[i] ^= 1
		if _, err := h["B"].ReadPaper(t.Context(), changed); err == nil {
			t.Fatalf("byte %d changed: accepted", i)
		}
	}
	parts := slices.Clone(codes[1])
	text := []byte(parts[1])
	text[len(text)/2] ^= 1
	parts[1] = string(text)
	if _, err := paper.Join(parts); err == nil {
		t.Error("a changed character was read")
	}
	// E is not in the signed list.
	stranger, err := envelope.Seal(envelope.Header{Version: envelope.Version, EntryID: "e-01JX0000000000000000000000", FileID: "f-01JX0000000000000000000000",
		Type: "transfer", Hospital: "E", Author: "x", CreatedAt: time.Now().Unix()}, []byte{0xa0}, map[string]hpke.PublicKey{"B": sealing(t, "B").PublicKey()}, signing("E"))
	if err != nil {
		t.Fatal(err)
	}
	{
		if _, err := h["B"].ReadPaper(t.Context(), stranger); !errors.Is(err, ErrNotEntry) {
			t.Fatalf("a stranger's entry: %v", err)
		}
		if _, err := h["B"].SubmitPaper(t.Context(), [][]byte{stranger}); !errors.Is(err, ErrNotEntry) {
			t.Fatalf("a stranger's entry submitted: %v", err)
		}
	}
}

// A and B both submit it: it exists once.
func TestSubmittedByBothItExistsOnce(t *testing.T) {
	l, h := network(t)
	file, codes := printed(t, l, h["A"])
	before := agreedCount(t, l)
	l.down.Store(false)
	res, err := h["B"].SubmitPaper(t.Context(), scanned(t, codes))
	if err != nil || len(res) != 2 || res[0].Answer != rules.Accepted || res[1].Answer != rules.Accepted {
		t.Fatalf("B submits: %+v %v", res, err)
	}
	h["A"].Flush(t.Context())
	if got := agreedCount(t, l) - before; got != 2 {
		t.Fatalf("%d new entries, want 2", got)
	}
	// Again at B: already there, nothing sent.
	res, err = h["B"].SubmitPaper(t.Context(), scanned(t, codes))
	if err != nil || res[0].Answer != "already_here" || res[1].Answer != "already_here" || agreedCount(t, l)-before != 2 {
		t.Fatalf("again: %+v %v", res, err)
	}
	if v, _ := h["B"].ReadPaper(t.Context(), scanned(t, codes)[1]); v.Here != "agreed" {
		t.Fatalf("B sees it as %s", v.Here)
	}
	_ = file
}

// A destroyed after printing: B submits it, and it is still signed by A.
func TestADestroyedBSubmitsItStillSignedByA(t *testing.T) {
	l, h := network(t)
	file, codes := printed(t, l, h["A"])
	delete(h, "A") // A's disk is gone: its queue never sends
	l.down.Store(false)
	if _, err := h["B"].SubmitPaper(t.Context(), scanned(t, codes)); err != nil {
		t.Fatal(err)
	}
	all := entriesOf(t)(h["B"].Read(t.Context(), file))
	last := all[len(all)-1]
	if last.Type != "transfer" || last.Hospital != "A" || last.Author != "director-1" || last.Label != "agreed" || !last.Readable {
		t.Fatalf("at B: %+v", last)
	}
	// B reads the whole file: the access it carried gives the earlier keys.
	if !all[0].Readable || all[0].Patient == nil {
		t.Fatalf("the first entry at B: %+v", all[0])
	}
}

// The transfer alone, without the access first, is rejected by the rules:
// B is not allowed to be sealed for it yet. The order on paper matters.
func TestTheAccessComesFirst(t *testing.T) {
	l, h := network(t)
	_, codes := printed(t, l, h["A"])
	l.down.Store(false)
	res, err := h["B"].SubmitPaper(t.Context(), scanned(t, codes)[1:])
	if err != nil || res[0].Answer != rules.Rejected {
		t.Fatalf("the transfer alone: %+v %v", res, err)
	}
}
