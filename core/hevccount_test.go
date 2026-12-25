package main

import (
	"math/rand"
	"testing"
)

// Build a synthetic stream: parameter sets, then pictures made of 1-3 slices each, with
// payloads that deliberately contain long zero runs (but never 00 00 01, as the format
// guarantees through emulation prevention).
func synth(pics int, rnd *rand.Rand) ([]byte, int) {
	var b []byte
	nal := func(typ byte, firstSlice bool, payload int) {
		b = append(b, 0, 0, 0, 1) // 4-byte start code is legal too
		b = append(b, typ<<1, 1)
		first := byte(0x00)
		if firstSlice {
			first = 0x80
		}
		b = append(b, first|byte(rnd.Intn(0x7f)))
		for i := 0; i < payload; i++ {
			x := byte(rnd.Intn(256))
			if i >= 2 && b[len(b)-1] == 0 && b[len(b)-2] == 0 && x <= 1 {
				x = 7 // emulation prevention
			}
			if rnd.Intn(40) == 0 {
				x = 0
			}
			b = append(b, x)
		}
	}
	nal(32, false, 20) // VPS
	nal(33, false, 40) // SPS
	nal(34, false, 10) // PPS
	for p := 0; p < pics; p++ {
		slices := 1 + rnd.Intn(3)
		typ := byte(1)
		if p%10 == 0 {
			typ = 19 // IDR
		}
		for s := 0; s < slices; s++ {
			nal(typ, s == 0, 50+rnd.Intn(4000))
		}
		if rnd.Intn(5) == 0 {
			nal(39, false, 8) // SEI
		}
	}
	return b, pics
}

func TestCounterMatchesAnyWayTheBytesArrive(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for round := 0; round < 40; round++ {
		stream, want := synth(50+rnd.Intn(200), rnd)
		for _, split := range []int{1, 2, 3, 5, 7, 64, 1000, 32768, len(stream)} {
			var c HEVCCounter
			for i := 0; i < len(stream); i += split {
				j := i + split
				if j > len(stream) {
					j = len(stream)
				}
				c.Write(stream[i:j])
			}
			if c.Pics != want {
				t.Fatalf("round %d, pieces of %d bytes: counted %d pictures, want %d", round, split, c.Pics, want)
			}
		}
		// ragged random splits too
		var c HEVCCounter
		for i := 0; i < len(stream); {
			j := i + 1 + rnd.Intn(9000)
			if j > len(stream) {
				j = len(stream)
			}
			c.Write(stream[i:j])
			i = j
		}
		if c.Pics != want {
			t.Fatalf("round %d, random pieces: counted %d, want %d", round, c.Pics, want)
		}
	}
}
