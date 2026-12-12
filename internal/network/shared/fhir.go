package shared

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/network/rules"
)

// FHIR R4 export of a shared file (issue #51, specification M3-20). Plain
// structs and encoding/json, no FHIR library. Only what this hospital reads
// and what is agreed goes out: an entry that was replaced, disputed, rejected
// or not readable here is left out, and so are the access entries.
//
// Every resource has one Provenance: who wrote it (the person), which
// hospital keeps it, and for a partner's result the partner that made it and
// the person who accepted it. The same entries give the same bytes: IDs come
// from the file and entry IDs, times from the entries, and nothing reads the
// clock.

const (
	fhirSystemMember = "urn:resilient-hospital:member"
	fhirSystemStaff  = "urn:resilient-hospital:staff:"
	fhirParticipant  = "http://terminology.hl7.org/CodeSystem/provenance-participant-type"
	fhirCategory     = "http://terminology.hl7.org/CodeSystem/observation-category"
)

type fhirBundle struct {
	ResourceType string            `json:"resourceType"`
	ID           string            `json:"id"`
	Type         string            `json:"type"`
	Entry        []fhirBundleEntry `json:"entry"`
}

type fhirBundleEntry struct {
	FullURL  string `json:"fullUrl"`
	Resource any    `json:"resource"`
}

type fhirCoding struct {
	System  string `json:"system"`
	Code    string `json:"code"`
	Display string `json:"display,omitempty"`
}

type fhirConcept struct {
	Coding []fhirCoding `json:"coding,omitempty"`
	Text   string       `json:"text,omitempty"`
}

type fhirIdentifier struct {
	System string `json:"system"`
	Value  string `json:"value"`
}

type fhirReference struct {
	Reference  string          `json:"reference,omitempty"`
	Type       string          `json:"type,omitempty"`
	Identifier *fhirIdentifier `json:"identifier,omitempty"`
	Display    string          `json:"display,omitempty"`
}

type fhirPatient struct {
	ResourceType string          `json:"resourceType"`
	ID           string          `json:"id"`
	Name         []fhirHumanName `json:"name,omitempty"`
	Gender       string          `json:"gender,omitempty"`
	BirthDate    string          `json:"birthDate,omitempty"`
}

type fhirHumanName struct {
	Text string `json:"text"`
}

type fhirComponent struct {
	Code        fhirConcept `json:"code"`
	ValueString string      `json:"valueString"`
}

type fhirNote struct {
	Text string `json:"text"`
}

type fhirObservation struct {
	ResourceType string          `json:"resourceType"`
	ID           string          `json:"id"`
	Status       string          `json:"status"`
	Category     []fhirConcept   `json:"category,omitempty"`
	Code         fhirConcept     `json:"code"`
	Subject      fhirReference   `json:"subject"`
	Issued       string          `json:"issued"`
	ValueString  string          `json:"valueString,omitempty"`
	Note         []fhirNote      `json:"note,omitempty"`
	Component    []fhirComponent `json:"component,omitempty"`
}

type fhirReport struct {
	ResourceType string        `json:"resourceType"`
	ID           string        `json:"id"`
	Status       string        `json:"status"`
	Code         fhirConcept   `json:"code"`
	Subject      fhirReference `json:"subject"`
	Issued       string        `json:"issued"`
	Conclusion   string        `json:"conclusion,omitempty"`
}

type fhirAgent struct {
	Type fhirConcept   `json:"type"`
	Who  fhirReference `json:"who"`
}

type fhirProvenance struct {
	ResourceType string          `json:"resourceType"`
	ID           string          `json:"id"`
	Target       []fhirReference `json:"target"`
	Recorded     string          `json:"recorded"`
	Agent        []fhirAgent     `json:"agent"`
}

// fhirDetails is what the export reads in an entry's details: the values of
// a laboratory result, the conclusion of an imaging report, and who made and
// accepted a partner's result.
type fhirDetails struct {
	Values []struct {
		Test  string `cbor:"test"`
		Value string `cbor:"value"`
		Unit  string `cbor:"unit"`
	} `cbor:"values"`
	Conclusion string `cbor:"conclusion"`
	MadeBy     string `cbor:"made_by"`
	AcceptedBy string `cbor:"accepted_by"`
}

// fhirUUID is a stable UUID for one resource of one file.
func fhirUUID(file, kind, id string) string {
	s := sha256.Sum256([]byte("resilient-hospital fhir v1\x00" + file + "\x00" + kind + "\x00" + id))
	s[6] = s[6]&0x0f | 0x80 // a custom name-derived UUID, version 8 layout
	s[8] = s[8]&0x3f | 0x80
	h := hex.EncodeToString(s[:16])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func fhirInstant(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

func fhirAgentOf(code, kind, system, value string) fhirAgent {
	return fhirAgent{
		Type: fhirConcept{Coding: []fhirCoding{{System: fhirParticipant, Code: code}}},
		Who:  fhirReference{Type: kind, Identifier: &fhirIdentifier{System: system, Value: value}, Display: value},
	}
}

var fhirLabels = map[string]string{"summary": "Shared summary", "care_event": "Care event", "transfer": "Transfer", "remark": "Remark"}

// FHIR gives the file's entries, as Read returns them, as a FHIR R4 bundle
// of type collection.
func FHIR(file string, all []Entry) ([]byte, error) {
	replaced := map[string]bool{}
	for _, e := range all {
		if e.Answer == rules.Accepted {
			for _, r := range e.Replaces {
				replaced[r] = true
			}
		}
	}
	b := fhirBundle{ResourceType: "Bundle", ID: fhirUUID(file, "Bundle", file), Type: "collection", Entry: []fhirBundleEntry{}}
	add := func(id string, r any) string {
		url := "urn:uuid:" + id
		b.Entry = append(b.Entry, fhirBundleEntry{url, r})
		return url
	}
	provenance := func(e Entry, target string, d fhirDetails) {
		agents := []fhirAgent{
			fhirAgentOf("author", "Practitioner", fhirSystemStaff+e.Hospital, e.Author),
			fhirAgentOf("custodian", "Organization", fhirSystemMember, e.Hospital),
		}
		if d.MadeBy != "" {
			agents = append(agents, fhirAgentOf("performer", "Organization", fhirSystemMember, d.MadeBy))
		}
		if d.AcceptedBy != "" {
			agents = append(agents, fhirAgentOf("verifier", "Practitioner", fhirSystemStaff+e.Hospital, d.AcceptedBy))
		}
		id := fhirUUID(file, "Provenance", e.EntryID)
		add(id, fhirProvenance{ResourceType: "Provenance", ID: id, Target: []fhirReference{{Reference: target}},
			Recorded: fhirInstant(e.CreatedAt), Agent: agents})
	}

	var subject fhirReference
	for _, e := range all {
		if e.Answer != rules.Accepted || !e.Readable || replaced[e.EntryID] {
			continue
		}
		var d fhirDetails
		if e.Details != nil {
			raw, err := cbor.Marshal(e.Details)
			if err != nil {
				return nil, fmt.Errorf("FHIR entry %s details: %w", e.EntryID, err)
			}
			if err := cbor.Unmarshal(raw, &d); err != nil {
				return nil, fmt.Errorf("FHIR entry %s details: %w", e.EntryID, err)
			}
		}
		status := "final"
		if e.Version > 1 {
			status = "amended"
		}
		id := fhirUUID(file, e.Type, e.EntryID)
		var url string
		switch {
		case e.Patient != nil && subject.Reference == "":
			p := fhirPatient{ResourceType: "Patient", ID: id, BirthDate: e.Patient.BirthDate,
				Gender: map[string]string{"F": "female", "M": "male", "U": "unknown"}[e.Patient.Sex]}
			if p.BirthDate == "" && e.Patient.BirthYear > 0 {
				p.BirthDate = time.Date(e.Patient.BirthYear, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006")
			}
			for _, n := range []string{e.Patient.NameFR, e.Patient.NameAR} {
				if n != "" {
					p.Name = append(p.Name, fhirHumanName{n})
				}
			}
			url = add(id, p)
			subject = fhirReference{Reference: url}
		case subject.Reference == "":
			continue // nothing is exported before the patient it is about
		case e.Type == "lab":
			o := fhirObservation{ResourceType: "Observation", ID: id, Status: status, Subject: subject, Issued: fhirInstant(e.CreatedAt),
				Category: []fhirConcept{{Coding: []fhirCoding{{System: fhirCategory, Code: "laboratory", Display: "Laboratory"}}}},
				Code:     fhirConcept{Text: "Laboratory result"}}
			for _, v := range d.Values {
				o.Component = append(o.Component, fhirComponent{fhirConcept{Text: v.Test}, strings.TrimSpace(v.Value + " " + v.Unit)})
			}
			if e.Text != "" {
				o.Note = []fhirNote{{e.Text}}
			}
			url = add(id, o)
		case e.Type == "imaging":
			conclusion := d.Conclusion
			if conclusion == "" {
				conclusion = e.Text
			}
			url = add(id, fhirReport{ResourceType: "DiagnosticReport", ID: id, Status: status, Code: fhirConcept{Text: "Imaging report"},
				Subject: subject, Issued: fhirInstant(e.CreatedAt), Conclusion: conclusion})
		case fhirLabels[e.Type] != "":
			url = add(id, fhirObservation{ResourceType: "Observation", ID: id, Status: status, Code: fhirConcept{Text: fhirLabels[e.Type]},
				Subject: subject, Issued: fhirInstant(e.CreatedAt), ValueString: e.Text})
		default:
			continue
		}
		provenance(e, url, d)
	}
	return json.Marshal(b)
}
