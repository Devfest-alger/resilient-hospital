package directory

import (
	"crypto/ed25519"
	"errors"
	"testing"
)

// majorityList is a version 1 list of A, B and C under the majority rule,
// trusted by a node.
func majorityList(t *testing.T) *List {
	t.Helper()
	c := content(1)
	c.Rule = Majority
	raw := signed(t, c, "A", "B")
	l, err := Found(raw, fingerprint(t, raw))
	if err != nil {
		t.Fatalf("Found: %v", err)
	}
	return l
}

// with returns c at version v with the extra hospitals.
func with(c Content, v uint64, names ...string) Content {
	c.Version = v
	c.Members = append([]Member(nil), c.Members...)
	for _, n := range names {
		b := byte(len(c.Members) + 1)
		c.Members = append(c.Members, member(n, "hospital", "10.42."+string('0'+b)+".1", "10.42."+string('0'+b)+".0/24"))
	}
	return c
}

func update(t *testing.T, l *List, raw []byte) *List {
	t.Helper()
	next, err := l.Update(raw)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	return next
}

// #178: D joins with 2 of 3; 1 of 3 is refused. The newcomer's own
// signature never counts.
func TestDJoinsWithTwoOfThree(t *testing.T) {
	l := majorityList(t)
	next := with(l.content, 2, "D")
	refuse(t, l, signed(t, next, "A"), ErrSignatures)
	refuse(t, l, signed(t, next, "A", "D"), ErrSignatures)
	got := update(t, l, signed(t, next, "A", "C"))
	if _, ok := got.Member("D"); !ok || got.Version() != 2 {
		t.Fatal("D is not in the new list")
	}
	if who, need := Signers(got.content); len(who) != 4 || need != 3 {
		t.Fatalf("after D: %v must sign, %d needed", who, need)
	}
}

// With four hospitals, three must sign; two are refused.
func TestFourHospitalsNeedThree(t *testing.T) {
	l := update(t, majorityList(t), signed(t, with(majorityList(t).content, 2, "D"), "A", "B"))
	next := with(l.content, 3, "E")
	refuse(t, l, signed(t, next, "A", "B"), ErrSignatures)
	refuse(t, l, signed(t, next, "A", "E", "B"), ErrSignatures) // E is not trusted yet
	if got := update(t, l, signed(t, next, "A", "B", "D")); got.Version() != 3 {
		t.Fatal("3 of 4 refused")
	}
	// Five hospitals: three of five.
	if who, need := Signers(update(t, l, signed(t, next, "B", "C", "D")).content); len(who) != 5 || need != 3 {
		t.Fatalf("five hospitals: %v, %d needed", who, need)
	}
}

// A hospital whose keys the new list changes cannot sign it, even with a
// majority: it would vouch for its own new key.
func TestAChangedKeyCannotSign(t *testing.T) {
	l := majorityList(t)
	next := with(l.content, 2)
	next.Members[2].SigningKey = signKey("C new").Public().(ed25519.PublicKey)
	raw, err := New(next)
	if err != nil {
		t.Fatal(err)
	}
	raw = signWith(t, raw, "A", signKey("A"))
	refuse(t, l, signWith(t, raw, "C", signKey("C")), ErrSignatures)
	refuse(t, l, signWith(t, raw, "C", signKey("C new")), ErrSignatures)
	// A and B replace C's key.
	if got := update(t, l, signWith(t, raw, "B", signKey("B"))); got.Version() != 2 {
		t.Fatal("two others could not replace C's key")
	}
}

// Dropping the rule back to two founders is a change like any other: the
// majority of the trusted list must sign it. And an unknown rule is refused.
func TestDroppingTheRuleNeedsTheMajority(t *testing.T) {
	l := update(t, majorityList(t), signed(t, with(majorityList(t).content, 2, "D"), "A", "B"))
	back := with(l.content, 3)
	back.Rule = ""
	// Two founders were enough under the old rule; under the trusted
	// list's majority rule, they are not.
	refuse(t, l, signed(t, back, "A", "B"), ErrSignatures)
	if got := update(t, l, signed(t, back, "A", "B", "C")); got.content.Rule != "" {
		t.Fatal("the rule did not change")
	}
	bad := content(1)
	bad.Rule = "anyone"
	if _, err := New(bad); err == nil {
		t.Fatal("an unknown rule was accepted")
	}
}

// Lists made before the rule keep their bytes and their rule.
func TestListsWithoutARuleAreUnchanged(t *testing.T) {
	l := founding(t)
	if who, need := Signers(l.content); need != 2 || len(who) != 3 {
		t.Fatalf("%v, %d", who, need)
	}
	// Moving to the majority rule is signed under the old rule.
	next := with(l.content, 2)
	next.Rule = Majority
	if got := update(t, l, signed(t, next, "A", "C")); got.content.Rule != Majority {
		t.Fatal("not moved to the majority rule")
	}
}

// Only hospitals sign and count: a laboratory in the list does neither.
func TestALaboratoryNeitherSignsNorCounts(t *testing.T) {
	l := majorityList(t)
	next := l.content
	next.Version = 2
	next.Members = append(append([]Member(nil), next.Members...), member("L1", "lab", "10.42.9.1", "10.42.9.0/24"))
	l = update(t, l, signed(t, next, "A", "B"))
	if who, need := Signers(l.content); len(who) != 3 || need != 2 {
		t.Fatalf("with a laboratory: %v, %d needed", who, need)
	}
	refuse(t, l, signed(t, with(l.content, 3, "D"), "A", "L1"), ErrSignatures)
}

// #187: a list that admitted D with 2 of 3 loads again, and a fresh node
// takes it with its fingerprint. One signature, or a bad one, still fails.
func TestAnAdmissionLoadsAgain(t *testing.T) {
	l := majorityList(t)
	got := update(t, l, signed(t, with(l.content, 2, "D"), "A", "C"))
	if _, err := Load(got.File()); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err := Found(got.File(), fingerprint(t, got.File())); err != nil {
		t.Fatalf("Found: %v", err)
	}
	one := signed(t, with(l.content, 2, "D"), "A")
	if _, err := Load(one); !errors.Is(err, ErrSignatures) {
		t.Fatalf("one signature loaded: %v", err)
	}
	raw, err := New(with(l.content, 2, "D"))
	if err != nil {
		t.Fatal(err)
	}
	raw = signWith(t, signWith(t, raw, "A", signKey("A")), "B", signKey("not B"))
	if _, err := Load(raw); !errors.Is(err, ErrSignatures) {
		t.Fatalf("a bad signature loaded: %v", err)
	}
	// Without the rule, only founders may sign, as before.
	if _, err := Load(signed(t, with(content(1), 1, "D"), "A", "D")); !errors.Is(err, ErrSignatures) {
		t.Fatalf("D signed a founders' list: %v", err)
	}
}
