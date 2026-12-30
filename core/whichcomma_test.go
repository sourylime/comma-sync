package main

import (
	"errors"
	"testing"
)

func TestKnownCommas(t *testing.T) {
	first := commaIdentity{"SHA256:first", "aaaa"}
	second := commaIdentity{"SHA256:second", "bbbb"}
	var m commaMemory
	if !m.knows(first) {
		t.Fatal("with none used yet, any comma is taken")
	}
	m.note(first)
	for name, c := range map[string]struct {
		id   commaIdentity
		want bool
	}{
		"the same one":                  {first, true},
		"reinstalled: new host key":     {commaIdentity{"SHA256:new", "aaaa"}, true},
		"device id can't be read":       {commaIdentity{"SHA256:first", ""}, true},
		"another one":                   {second, false},
		"another one without device id": {commaIdentity{"SHA256:second", ""}, false},
	} {
		if m.knows(c.id) != c.want {
			t.Errorf("%s: knows = %v", name, !c.want)
		}
	}
	m.note(second) // the user said it is theirs
	if !m.knows(first) || !m.knows(second) || len(m.Earlier) != 1 {
		t.Fatalf("both commas of a home with two: %+v", m)
	}
	m.note(first)
	if !m.knows(second) || len(m.Earlier) != 1 || m.HostFP != first.HostFP {
		t.Fatalf("back to the first: %+v", m)
	}
	m.note(commaIdentity{HostFP: first.HostFP}) // the id couldn't be read this time
	if m.DongleID != "aaaa" {
		t.Errorf("the device id was forgotten: %+v", m)
	}
	for i := 0; i < 2*earlierCommas; i++ {
		m.note(commaIdentity{HostFP: string(rune('a' + i))})
	}
	if len(m.Earlier) != earlierCommas {
		t.Errorf("%d earlier commas kept", len(m.Earlier))
	}
}

// A device that accepts our key and looks like a comma is not used on its own say-so.
func TestOtherCommaIsNotUsedUntilAccepted(t *testing.T) {
	key, _ := sweepSetup(t)
	port := commaLike(t, key)
	writeCacheJSON(commaMemoryName, commaMemory{HostFP: "SHA256:mine", DongleID: "aaaa"})

	s := &commaSearch{port: port}
	if ok, why := s.confirm("127.0.0.1", false); ok || !errors.Is(why, errOtherComma) {
		t.Fatalf("ok %v, why %v", ok, why)
	}
	if !s.sawOtherComma() || loadCommaMemory().HostFP != "SHA256:mine" {
		t.Fatalf("the stranger was remembered: %+v", loadCommaMemory())
	}

	t.Setenv("ACCEPT_COMMA", "1")
	s = &commaSearch{port: port}
	if ok, why := s.confirm("127.0.0.1", false); !ok {
		t.Fatal(why)
	}
	takeVerified("127.0.0.1", port).Close()

	t.Setenv("ACCEPT_COMMA", "")
	s = &commaSearch{port: port}
	if ok, why := s.confirm("127.0.0.1", false); !ok {
		t.Fatalf("asked a second time: %v", why)
	}
	takeVerified("127.0.0.1", port).Close()
	if m := loadCommaMemory(); len(m.Earlier) != 1 || m.Earlier[0].DongleID != "aaaa" {
		t.Errorf("the first comma was forgotten: %+v", m)
	}
}
