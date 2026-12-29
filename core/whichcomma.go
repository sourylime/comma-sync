package main

// Which comma this is. A login only proves that the other side accepts our key, and anything
// on the network can do that. So a comma that is none of the ones used before is not copied
// from until the user says it is theirs.

import (
	"errors"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

// commaIdentity is how one comma is recognised. Its SSH host key changes when it is
// reinstalled and its device id stays, so either one matching is enough.
type commaIdentity struct {
	HostFP   string `json:"hostFP,omitempty"`
	DongleID string `json:"dongleId,omitempty"`
}

func (a commaIdentity) same(b commaIdentity) bool {
	return (a.HostFP != "" && a.HostFP == b.HostFP) || (a.DongleID != "" && a.DongleID == b.DongleID)
}

// earlierCommas is how many other commas are remembered, for a home with more than one.
const earlierCommas = 8

// knows reports whether id is a comma used before. With none used yet, any one is.
func (m commaMemory) knows(id commaIdentity) bool {
	current := commaIdentity{m.HostFP, m.DongleID}
	if current == (commaIdentity{}) || current.same(id) {
		return true
	}
	return slices.ContainsFunc(m.Earlier, id.same)
}

// note makes id the comma used last, keeping the one it replaces among the earlier ones.
func (m *commaMemory) note(id commaIdentity) {
	current := commaIdentity{m.HostFP, m.DongleID}
	if current.same(id) { // the same comma: keep what this connection couldn't tell
		if id.HostFP != "" {
			m.HostFP = id.HostFP
		}
		if id.DongleID != "" {
			m.DongleID = id.DongleID
		}
		return
	}
	earlier := slices.DeleteFunc(slices.Clone(m.Earlier), id.same)
	if current != (commaIdentity{}) {
		earlier = append([]commaIdentity{current}, earlier...)
	}
	m.Earlier = earlier[:min(len(earlier), earlierCommas)]
	m.HostFP, m.DongleID = id.HostFP, id.DongleID
}

// identityOf reads who the comma at the other end of c is.
func identityOf(c *ssh.Client) commaIdentity {
	var id commaIdentity
	if v, ok := connInfos.Load(c); ok {
		id.HostFP = v.(connInfo).hostFP
	}
	if out, err := runCmd(c, "cat /data/params/d/DongleId 2>/dev/null"); err == nil {
		d := strings.TrimSpace(out)
		// A comma that isn't registered says so instead of an id, as every other one does.
		if len(d) <= 64 && !strings.ContainsAny(d, " \n/") && d != "UnregisteredDevice" {
			id.DongleID = d
		}
	}
	return id
}

// errOtherComma: a comma answered, and it isn't one used before. The apps look for these
// words to offer "Use This Comma".
var errOtherComma = errors.New("this isn't the comma you used before (its SSH key and device id are both new), " +
	"so nothing was copied from it. If it is yours, open Index Drives and choose Use This Comma")
