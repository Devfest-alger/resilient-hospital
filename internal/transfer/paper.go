package transfer

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Devfest-alger/resilient-hospital/internal/network/shared"
	"github.com/Devfest-alger/resilient-hospital/internal/paper"
)

// PaperFiles is the shared file, as the printed form uses it (#46).
type PaperFiles interface {
	PaperEntries(ctx context.Context, file, peer string) ([][]byte, error)
	ReadPaper(ctx context.Context, raw []byte) (shared.PaperView, error)
	SubmitPaper(ctx context.Context, entries [][]byte) ([]shared.Result, error)
}

// Printed is one entry of the form, as the codes that carry it.
type Printed struct {
	What  string   `json:"what"` // access_grant, then transfer
	Codes []string `json:"codes"`
}

// Paper gives the codes printed on form n°03 once the director on duty has
// confirmed: the access given to the receiving hospital, then the transfer.
// They are the signed, sealed entries: with the network dead, they travel
// with the patient, and the receiving hospital submits them for agreement.
func (s *Service) Paper(ctx context.Context, by, id string) ([]Printed, error) {
	if s.Printed == nil {
		return nil, ErrNotFound
	}
	t, err := s.Get(ctx, "out", id)
	if err != nil {
		return nil, err
	}
	if t.State != Confirmed && t.State != Arrived && t.State != ToCheck {
		return nil, ErrState
	}
	raw, err := s.Printed.PaperEntries(ctx, t.FileID, t.Peer)
	if errors.Is(err, shared.ErrNoPaper) {
		return nil, ErrState
	}
	if err != nil {
		return nil, err
	}
	out := make([]Printed, 0, len(raw))
	for i, r := range raw {
		codes, err := paper.Parts(r)
		if err != nil {
			return nil, err
		}
		out = append(out, Printed{What: []string{"access_grant", "transfer"}[i], Codes: codes})
	}
	s.record(ctx, by, t.Patient, "transfer.paper", t.ID, t.Peer)
	return out, nil
}

// Scanned is what a scanned entry shows.
type Scanned struct {
	shared.PaperView
	Result *shared.Result `json:"result,omitempty"` // once submitted
}

// MaxScanned is the most entries read at once: a form holds two.
const MaxScanned = 4

// ScanPaper reads entries scanned from a form, each as all its codes. With
// submit, it puts them in this hospital's queue, in the order given, to be
// agreed when the others answer.
func (s *Service) ScanPaper(ctx context.Context, by string, entries [][]string, submit bool) ([]Scanned, error) {
	if s.Printed == nil {
		return nil, ErrNotFound
	}
	if len(entries) == 0 || len(entries) > MaxScanned {
		return nil, fmt.Errorf("%w: give one to %d entries", ErrInvalid, MaxScanned)
	}
	var raw [][]byte
	out := make([]Scanned, 0, len(entries))
	for i, codes := range entries {
		r, err := paper.Join(codes)
		if err != nil {
			return nil, fmt.Errorf("%w: entry %d: %s", ErrInvalid, i+1, strings.TrimPrefix(err.Error(), "paper: "))
		}
		v, err := s.Printed.ReadPaper(ctx, r)
		if errors.Is(err, shared.ErrNotEntry) {
			return nil, fmt.Errorf("%w: entry %d is not signed by a hospital of the signed list", ErrInvalid, i+1)
		}
		if err != nil {
			return nil, err
		}
		raw = append(raw, r)
		out = append(out, Scanned{PaperView: v})
	}
	// The access first, whatever order they were scanned in: the rules
	// refuse a transfer sealed for a hospital without access yet.
	order := make([]int, len(out))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool {
		return out[order[x]].Type == "access_grant" && out[order[y]].Type != "access_grant"
	})
	sortedRaw, sortedOut := make([][]byte, len(raw)), make([]Scanned, len(out))
	for k, i := range order {
		sortedRaw[k], sortedOut[k] = raw[i], out[i]
	}
	raw, out = sortedRaw, sortedOut
	action := "paper.read"
	if submit {
		action = "paper.submit"
		res, err := s.Printed.SubmitPaper(ctx, raw)
		for i := range res {
			out[i].Result = &res[i]
		}
		if err != nil {
			return out, err
		}
	}
	for _, v := range out {
		s.record(ctx, by, "", action, v.EntryID+" "+v.Type+" signed by "+v.SignedBy, v.SignedBy)
	}
	return out, nil
}
