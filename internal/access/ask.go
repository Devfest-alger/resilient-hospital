package access

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"strings"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

// AnswerWithin is how long a doctor waits for the other hospitals.
const AnswerWithin = 5 * time.Second

// Status is what one hospital said.
type Status string

const (
	Known      Status = "known"   // it holds the file
	Unknown    Status = "unknown" // it answered that it does not
	Unanswered Status = "unanswered"
	Refused    Status = "refused"
	Limited    Status = "limited" // too many requests this hour
)

// HospitalAnswer is what one hospital said.
type HospitalAnswer struct {
	Hospital string
	Status   Status
	Summary  Summary
}

// Result is what every hospital said. Each listed hospital is in it, so one
// that did not answer cannot be missed.
type Result struct{ Hospitals []HospitalAnswer }

// AskAll asks every listed hospital at the same time, this one included, and
// waits AnswerWithin at most.
func AskAll(ctx context.Context, list *directory.List, ask func(ctx context.Context, hospital string) (EmergencyAnswer, error)) (Result, error) {
	if list == nil {
		return Result{}, errors.New("access: there is no list of members")
	}
	ctx, cancel := context.WithTimeout(ctx, AnswerWithin)
	defer cancel()

	type reply struct {
		i      int
		answer EmergencyAnswer
		err    error
	}
	names := list.Hospitals()
	replies := make(chan reply, len(names)) // a late reply never blocks
	r := Result{make([]HospitalAnswer, len(names))}
	for i, name := range names {
		r.Hospitals[i] = HospitalAnswer{Hospital: name, Status: Unanswered}
		go func() {
			a, err := ask(ctx, name)
			replies <- reply{i, a, err}
		}()
	}
	for range names {
		select {
		case <-ctx.Done():
			return r, nil
		case got := <-replies:
			h := &r.Hospitals[got.i]
			switch {
			case got.err == nil && got.answer.Known:
				h.Status, h.Summary = Known, got.answer.Summary
			case got.err == nil:
				h.Status = Unknown
			case errors.Is(got.err, ErrTooMany):
				h.Status = Limited
			case errors.Is(got.err, ErrDenied):
				h.Status = Refused
			}
		}
	}
	return r, nil
}

// Answered counts the hospitals that said whether they hold the file.
func (r Result) Answered() int {
	n := 0
	for _, h := range r.Hospitals {
		if h.Status == Known || h.Status == Unknown {
			n++
		}
	}
	return n
}

// Found reports whether a hospital gave a summary.
func (r Result) Found() bool {
	for _, h := range r.Hospitals {
		if h.Status == Known {
			return true
		}
	}
	return false
}

//go:embed emergency.html
var pages embed.FS

var page = template.Must(template.New("emergency.html").Funcs(template.FuncMap{
	"fill": func(text string, a ...any) string { return fmt.Sprintf(text, a...) },
	"pair": func(t texts, i Items) any {
		return struct {
			T texts
			I Items
		}{t, i}
	},
}).ParseFS(pages, "emergency.html"))

type texts struct {
	Lang, Dir                                           string
	Answered, Partial, Impossible, Nothing              string
	Allergies, Blood, Medicines, Conditions             string
	NotRecorded, Empty, Disputed                        string
	Unknown, Unanswered, Refused, Limited, SummaryTitle string
}

var languages = map[string]texts{
	"fr": {
		Lang: "fr", Dir: "ltr",
		Answered:   "%d hôpitaux sur %d ont répondu",
		Partial:    "Attention : informations incomplètes. Des allergies peuvent manquer.",
		Impossible: "Accès d'urgence impossible pour le moment : aucun hôpital ayant répondu ne détient ce dossier, et d'autres n'ont pas répondu. Considérez que rien n'est connu de ce patient.",
		Nothing:    "Aucun hôpital ne détient ce dossier. Considérez que rien n'est connu de ce patient.",
		Allergies:  "Allergies", Blood: "Groupe sanguin", Medicines: "Médicaments", Conditions: "Maladies importantes",
		NotRecorded: "Non renseigné", Empty: "Liste vide : à confirmer",
		Disputed: "À vérifier : deux versions existent, les deux sont affichées.",
		Unknown:  "ne détient pas ce dossier", Unanswered: "N'A PAS RÉPONDU",
		Refused: "a refusé la demande", Limited: "limite de demandes atteinte : téléphonez",
		SummaryTitle: "Résumé de l'hôpital %s",
	},
	"ar": {
		Lang: "ar", Dir: "rtl",
		Answered:   "عدد المستشفيات التي أجابت: %d من %d",
		Partial:    "تنبيه: المعلومات غير كاملة. قد تكون هناك حساسية غير مذكورة.",
		Impossible: "الوصول الطارئ غير ممكن حاليا: لا يوجد الملف لدى المستشفيات التي أجابت، وهناك مستشفيات لم تجب. اعتبر أنه لا توجد أي معلومات عن هذا المريض.",
		Nothing:    "لا يوجد هذا الملف في أي مستشفى. اعتبر أنه لا توجد أي معلومات عن هذا المريض.",
		Allergies:  "الحساسية", Blood: "فصيلة الدم", Medicines: "الأدوية", Conditions: "الأمراض المهمة",
		NotRecorded: "غير مسجل", Empty: "القائمة فارغة: يجب التأكد",
		Disputed: "للتحقق: توجد نسختان، وكلتاهما معروضة.",
		Unknown:  "لا يملك هذا الملف", Unanswered: "لم يجب",
		Refused: "رفض الطلب", Limited: "تم بلوغ الحد الأقصى للطلبات: اتصل هاتفيا",
		SummaryTitle: "ملخص من مستشفى %s",
	},
}

// Show writes the result as HTML, in "fr" or "ar".
func (r Result) Show(w io.Writer, lang string) error {
	t, ok := languages[strings.ToLower(lang)]
	if !ok {
		return fmt.Errorf("access: no texts in %q", lang)
	}
	return page.Execute(w, struct {
		T texts
		R Result
	}{t, r})
}
