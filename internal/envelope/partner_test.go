package envelope

import (
	"errors"
	"testing"
)

// A partner's result is signed with the same code as an entry, under its own
// label: it never passes for an entry, a bundle or an announcement, and none
// of them passes for a partner's result.
func TestPartnerSignature(t *testing.T) {
	body := []byte("\xa1\x61x\x01") // {"x": 1}
	raw, err := SignPartner(body, "B", hosp["B"].sign, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	got, signer, err := VerifyPartner(raw, directory{}, 1<<10)
	if err != nil || signer != "B" || string(got) != string(body) {
		t.Fatalf("VerifyPartner: %q %q %v", got, signer, err)
	}
	for i := range raw {
		changed := append([]byte(nil), raw...)
		changed[i] ^= 1
		if _, _, err := VerifyPartner(changed, directory{}, 1<<10); err == nil {
			t.Fatalf("byte %d changed and still accepted", i)
		}
	}
	if _, _, err := VerifyPartner(raw, directory{}, len(raw)-1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
	if _, err := SignPartner(body, "../B", hosp["B"].sign, 1<<10); err == nil {
		t.Error("an odd signer name was accepted")
	}

	if _, err := Verify(raw, directory{}); err == nil {
		t.Error("a partner's result was taken for an entry")
	}
	if _, _, err := VerifyBundle(raw, directory{}, 1<<10); err == nil {
		t.Error("a partner's result was taken for a bundle")
	}
	if _, _, err := VerifyPartner(seal(t, header()), directory{}, maxEntry); !errors.Is(err, ErrSignature) {
		t.Errorf("an entry was taken for a partner's result: %v", err)
	}
	bundle, err := SignBundle(body, "B", hosp["B"].sign, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyPartner(bundle, directory{}, 1<<10); !errors.Is(err, ErrSignature) {
		t.Errorf("a bundle was taken for a partner's result: %v", err)
	}
}
