package envelope

import (
	"errors"
	"testing"
)

// A courier bundle is signed with the same code as an entry, under its own
// label: a bundle signature never passes for an entry or an announcement, and
// the reverse.
func TestBundleSignature(t *testing.T) {
	body := []byte("\xa1\x61x\x01") // {"x": 1}
	raw, err := SignBundle(body, "B", hosp["B"].sign, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	got, signer, err := VerifyBundle(raw, directory{}, 1<<10)
	if err != nil || signer != "B" || string(got) != string(body) {
		t.Fatalf("VerifyBundle: %q %q %v", got, signer, err)
	}

	for i := range raw {
		changed := append([]byte(nil), raw...)
		changed[i] ^= 1
		if _, _, err := VerifyBundle(changed, directory{}, 1<<10); err == nil {
			t.Fatalf("byte %d changed and still accepted", i)
		}
	}
	if _, _, err := VerifyBundle(raw, directory{}, len(raw)-1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
	unknown, err := SignBundle(body, "Z", hosp["B"].sign, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyBundle(unknown, directory{}, 1<<10); !errors.Is(err, ErrSignature) {
		t.Errorf("unknown signer: %v", err)
	}
	if _, err := SignBundle(body, "../B", hosp["B"].sign, 1<<10); err == nil {
		t.Error("an odd signer name was accepted")
	}

	// Each kind of signed message has its own label.
	if _, err := Verify(raw, directory{}); err == nil {
		t.Error("a bundle was taken for an entry")
	}
	if _, _, err := VerifyAnnouncement(raw, directory{}, now); err == nil {
		t.Error("a bundle was taken for an announcement")
	}
	if _, _, err := VerifyBundle(seal(t, header()), directory{}, maxEntry); !errors.Is(err, ErrSignature) {
		t.Errorf("an entry was taken for a bundle: %v", err)
	}
	ring, _ := newRing(t, now)
	ann, err := ring.Announce("A", hosp["A"].sign)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyBundle(ann, directory{}, 1<<10); !errors.Is(err, ErrSignature) {
		t.Errorf("an announcement was taken for a bundle: %v", err)
	}
}

// A courier receipt has a label of its own: it never passes for a bundle,
// an entry or an announcement, and none of them passes for a receipt.
func TestReceiptSignature(t *testing.T) {
	body := []byte("\xa1\x61x\x01") // {"x": 1}
	raw, err := SignReceipt(body, "B", hosp["B"].sign, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	got, signer, err := VerifyReceipt(raw, directory{}, 1<<10)
	if err != nil || signer != "B" || string(got) != string(body) {
		t.Fatalf("VerifyReceipt: %q %q %v", got, signer, err)
	}
	for i := range raw {
		changed := append([]byte(nil), raw...)
		changed[i] ^= 1
		if _, _, err := VerifyReceipt(changed, directory{}, 1<<10); err == nil {
			t.Fatalf("byte %d changed and still accepted", i)
		}
	}
	if _, _, err := VerifyReceipt(raw, directory{}, len(raw)-1); !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
	unknown, err := SignReceipt(body, "Z", hosp["B"].sign, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyReceipt(unknown, directory{}, 1<<10); !errors.Is(err, ErrSignature) {
		t.Errorf("unknown signer: %v", err)
	}
	if _, err := SignReceipt(body, "../B", hosp["B"].sign, 1<<10); err == nil {
		t.Error("an odd signer name was accepted")
	}

	bundle, err := SignBundle(body, "B", hosp["B"].sign, 1<<10)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := VerifyReceipt(bundle, directory{}, 1<<10); !errors.Is(err, ErrSignature) {
		t.Errorf("a bundle was taken for a receipt: %v", err)
	}
	if _, _, err := VerifyBundle(raw, directory{}, 1<<10); !errors.Is(err, ErrSignature) {
		t.Errorf("a receipt was taken for a bundle: %v", err)
	}
	if _, err := Verify(raw, directory{}); err == nil {
		t.Error("a receipt was taken for an entry")
	}
	if _, _, err := VerifyAnnouncement(raw, directory{}, now); err == nil {
		t.Error("a receipt was taken for an announcement")
	}
	if _, _, err := VerifyReceipt(seal(t, header()), directory{}, maxEntry); !errors.Is(err, ErrSignature) {
		t.Errorf("an entry was taken for a receipt: %v", err)
	}
}
