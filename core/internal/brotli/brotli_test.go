package brotli

import (
	"bytes"
	"math/rand"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func pack(t testing.TB, b []byte, args ...string) []byte {
	if _, err := exec.LookPath("brotli"); err != nil {
		t.Skip("needs the brotli tool")
	}
	c := exec.Command("brotli", append(args, "-c")...)
	c.Stdin = bytes.NewReader(b)
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func samples() map[string][]byte {
	r := rand.New(rand.NewSource(1))
	noise := make([]byte, 300_000)
	r.Read(noise)
	few := make([]byte, 200_000)
	for i := range few {
		few[i] = "aab\x00\xff"[r.Intn(5)]
	}
	s := map[string][]byte{"nothing": nil, "one": []byte("x"), "noise": noise, "few": few,
		"words": []byte(strings.Repeat("The time of the government and its History; Международный (information) <a href=\"http://www.example.com/\">", 40)),
		"zeros": make([]byte, 1<<20)}
	for _, f := range []string{"brotli.go", "words.go", "dictionary.bin"} {
		s[f], _ = os.ReadFile(f)
	}
	return s
}

func TestDecode(t *testing.T) {
	for name, b := range samples() {
		for _, args := range [][]string{{"-q", "1"}, {"-q", "5", "-w", "12"}, {"-q", "9"}, {"-q", "11"}, {"-q", "11", "-w", "24"}} {
			got, err := Decode(pack(t, b, args...), len(b))
			if err != nil || !bytes.Equal(got, b) {
				t.Errorf("%s with %v: %v, %d bytes of %d", name, args, err, len(got), len(b))
			}
		}
	}
}

// Without the brotli tool: a few words, some of them from the dictionary.
func TestDecodeKnown(t *testing.T) {
	packed := []byte(knownPacked)
	if got, err := Decode(packed, 1000); err != nil || string(got) != knownText {
		t.Errorf("%q, %v", got, err)
	}
	if _, err := Decode(packed, 10); err == nil {
		t.Error("more than allowed was unpacked")
	}
}

// Damaged data gives an error or something wrong, never a crash or more than was allowed.
func TestDecodeDamaged(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	inputs := [][]byte{[]byte(knownPacked)}
	if _, err := exec.LookPath("brotli"); err == nil {
		s := samples()
		inputs = append(inputs, pack(t, s["words.go"], "-q", "11"), pack(t, s["few"][:3000], "-q", "9"))
	}
	for _, in := range inputs {
		for n := range min(len(in), 400) {
			if got, err := Decode(in[:n], 1<<20); err == nil && n < len(in)-1 && len(got) > 1<<20 {
				t.Fatal("too much")
			}
		}
		for range 4000 {
			b := bytes.Clone(in)
			for range 1 + r.Intn(4) {
				b[r.Intn(len(b))] ^= 1 << r.Intn(8)
			}
			if got, _ := Decode(b, 1<<20); len(got) > 1<<20 {
				t.Fatal("too much")
			}
		}
	}
}

const knownText = "The government of the United States, information about the time of the History of the World.\n"
const knownPacked = "\x1f\x5c\x00\x80\xa5\x15\x40\xcc\xde\x20\x43\x0e\x1c\xdb\x52\x6a\x17\x0c\x36\xc6\xd6\x74\x0b\xd5\x0e\x8b\xe1\x9f\xe0\xbe\xda\x3c\x86\xcf\xdc\xce\x53\x00"
