// Package brotli unpacks Brotli data (RFC 7932).
package brotli

import (
	_ "embed"
	"errors"
	"math/bits"
)

//go:embed dictionary.bin
var dictionary []byte

var errData = errors.New("brotli: damaged data")

// reader takes bits from the lowest up. Past the end it gives zeros and remembers that.
type reader struct {
	b    []byte
	pos  int
	acc  uint64
	n    uint // bits in acc
	over uint // zero bits made up
}

func (r *reader) fill() {
	for r.n <= 56 {
		if r.pos < len(r.b) {
			r.acc |= uint64(r.b[r.pos]) << r.n
			r.pos++
		} else {
			r.over += 8
		}
		r.n += 8
	}
}

func (r *reader) bits(n uint) int {
	if n > r.n {
		r.fill()
	}
	v := r.acc & (1<<n - 1)
	r.acc >>= n
	r.n -= n
	return int(v)
}

// spent: more was read than there is.
func (r *reader) spent() bool { return r.over > r.n }

// A Huffman table looks up the first bits directly; longer codes go on in a second table.
const rootBits = 8

type entry struct {
	len uint8  // of the code; in the first table over rootBits: how many bits the second one takes, plus rootBits
	val uint16 // the symbol, or where the second table begins
}

type huffman []entry

func (r *reader) symbol(h huffman) int {
	if r.n < 15 {
		r.fill()
	}
	e := h[r.acc&(1<<rootBits-1)]
	if e.len > rootBits {
		e = h[int(e.val)+int(r.acc>>rootBits&(1<<(e.len-rootBits)-1))]
	}
	r.acc >>= e.len
	r.n -= uint(e.len)
	return int(e.val)
}

// newHuffman makes the table for symbols with codes of these lengths, 0 for none.
func newHuffman(lens []uint8) (huffman, error) {
	var count [16]int
	symbols, last := 0, 0
	for s, l := range lens {
		if l > 0 {
			count[l]++
			symbols, last = symbols+1, s
		}
	}
	h := make(huffman, 1<<rootBits, 1<<rootBits+64)
	if symbols == 1 {
		for i := range h {
			h[i] = entry{0, uint16(last)}
		}
		return h, nil
	}
	var next [16]int
	code, space := 0, 0
	for l := 1; l < 16; l++ {
		code = (code + count[l-1]) << 1
		if l == 1 {
			code = 0
		}
		next[l] = code
		space += count[l] << (15 - l)
	}
	if space != 1<<15 {
		return nil, errData
	}
	// How long the second tables have to be, by the first bits.
	var deep [1 << rootBits]uint8
	codes := make([]uint16, len(lens))
	for s, l := range lens {
		if l == 0 {
			continue
		}
		c := bits.Reverse16(uint16(next[l])) >> (16 - l)
		next[l]++
		codes[s] = c
		if l > rootBits {
			deep[c&(1<<rootBits-1)] = max(deep[c&(1<<rootBits-1)], l-rootBits)
		}
	}
	for i, d := range deep {
		if d > 0 {
			h[i] = entry{rootBits + d, uint16(len(h))}
			h = append(h, make(huffman, 1<<d)...)
		}
	}
	for s, l := range lens {
		switch {
		case l == 0:
		case l <= rootBits:
			for i := int(codes[s]); i < 1<<rootBits; i += 1 << l {
				h[i] = entry{l, uint16(s)}
			}
		default:
			at := h[codes[s]&(1<<rootBits-1)]
			for i := int(codes[s] >> rootBits); i < 1<<(at.len-rootBits); i += 1 << (l - rootBits) {
				h[int(at.val)+i] = entry{l, uint16(s)}
			}
		}
	}
	return h, nil
}

var lengthOrder = [18]uint8{1, 2, 3, 4, 0, 5, 17, 6, 16, 7, 8, 9, 10, 11, 12, 13, 14, 15}

// prefixCode reads the description of a prefix code (section 3 of the RFC).
func (r *reader) prefixCode(alphabet int) (huffman, error) {
	lens := make([]uint8, alphabet)
	skip := r.bits(2)
	if skip == 1 { // a few symbols, listed
		width := uint(bits.Len(uint(alphabet - 1)))
		n := r.bits(2) + 1
		var s [4]int
		for i := range n {
			s[i] = r.bits(width)
			if s[i] >= alphabet {
				return nil, errData
			}
			for j := range i {
				if s[i] == s[j] {
					return nil, errData
				}
			}
		}
		shape := [][4]uint8{{1}, {1, 1}, {1, 2, 2}, {2, 2, 2, 2}}[n-1]
		if n == 4 && r.bits(1) == 1 {
			shape = [4]uint8{1, 2, 3, 3}
		}
		for i := range n {
			lens[s[i]] = shape[i]
		}
		return newHuffman(lens)
	}
	// The lengths are packed with a code of their own.
	var ll [18]uint8
	space, codes := 32, 0
	for i := skip; i < 18 && space > 0; i++ {
		var l uint8
		switch r.bits(2) {
		case 0:
			l = 0
		case 1:
			l = 4
		case 2:
			l = 3
		case 3:
			if r.bits(1) == 0 {
				l = 2
			} else if r.bits(1) == 0 {
				l = 1
			} else {
				l = 5
			}
		}
		ll[lengthOrder[i]] = l
		if l > 0 {
			space -= 32 >> l
			codes++
		}
	}
	if codes != 1 && space != 0 {
		return nil, errData
	}
	h, err := newHuffman(ll[:])
	if err != nil {
		return nil, err
	}
	left, prev := 1<<15, uint8(8)
	run, runOf := 0, -1
	for s := 0; s < alphabet && left > 0; {
		if r.spent() {
			return nil, errData
		}
		c := r.symbol(h)
		if c < 16 {
			lens[s] = uint8(c)
			s++
			run, runOf = 0, -1
			if c > 0 {
				prev = uint8(c)
				left -= 1 << 15 >> c
			}
			continue
		}
		extra, of := uint(2), int(prev)
		if c == 17 {
			extra, of = 3, 0
		}
		if of != runOf {
			run, runOf = 0, of
		}
		was := run
		if run > 0 {
			run = (run - 2) << extra
		}
		run += r.bits(extra) + 3
		n := run - was
		if s+n > alphabet {
			return nil, errData
		}
		if of > 0 {
			for i := range n {
				lens[s+i] = uint8(of)
			}
			left -= n << 15 >> of
		}
		s += n
	}
	if left != 0 {
		return nil, errData
	}
	return newHuffman(lens)
}

// number reads the 1 to 256 of the block and tree counts.
func (r *reader) number() int {
	if r.bits(1) == 0 {
		return 1
	}
	n := uint(r.bits(3))
	return 1<<n + r.bits(n) + 1
}

// blocks is how one of the three kinds of data switches between its codes.
type blocks struct {
	types       int
	typeCode    huffman
	lengthCode  huffman
	now, before int
	left        int
}

var blockBase = [26]int{1, 5, 9, 13, 17, 25, 33, 41, 49, 65, 81, 97, 113, 145, 177, 209, 241, 305, 369, 497, 753, 1265, 2289, 4337, 8433, 16625}
var blockExtra = [26]uint{2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 6, 6, 7, 8, 9, 10, 11, 12, 13, 24}

func (r *reader) blockLength(h huffman) int {
	c := r.symbol(h)
	return blockBase[c] + r.bits(blockExtra[c])
}

func (r *reader) readBlocks() (b blocks, err error) {
	b.types, b.before, b.left = r.number(), 1, 1<<30
	if b.types < 2 {
		return b, nil
	}
	if b.typeCode, err = r.prefixCode(b.types + 2); err != nil {
		return b, err
	}
	if b.lengthCode, err = r.prefixCode(26); err != nil {
		return b, err
	}
	b.left = r.blockLength(b.lengthCode)
	return b, nil
}

func (r *reader) nextBlock(b *blocks) error {
	if b.types < 2 {
		return errData // it can't be this long
	}
	t := r.symbol(b.typeCode)
	switch t {
	case 0:
		t = b.before
	case 1:
		t = b.now + 1
	default:
		t -= 2
	}
	if t >= b.types {
		t -= b.types
	}
	b.before, b.now = b.now, t
	b.left = r.blockLength(b.lengthCode)
	return nil
}

// contextMap says which code each context of each block type uses.
func (r *reader) contextMap(size int) ([]uint8, int, error) {
	trees := r.number()
	m := make([]uint8, size)
	if trees < 2 {
		return m, trees, nil
	}
	zeros := 0
	if r.bits(1) == 1 {
		zeros = r.bits(4) + 1
	}
	h, err := r.prefixCode(trees + zeros)
	if err != nil {
		return nil, 0, err
	}
	for i := 0; i < size; {
		if r.spent() {
			return nil, 0, errData
		}
		c := r.symbol(h)
		switch {
		case c == 0:
			i++
		case c <= zeros:
			i += 1<<c + r.bits(uint(c))
			if i > size {
				return nil, 0, errData
			}
		default:
			m[i] = uint8(c - zeros)
			i++
		}
	}
	if r.bits(1) == 1 { // moved to the front
		var order [256]uint8
		for i := range order {
			order[i] = uint8(i)
		}
		for i, at := range m {
			v := order[at]
			copy(order[1:int(at)+1], order[:at])
			order[0] = v
			m[i] = v
		}
	}
	return m, trees, nil
}

func (r *reader) codes(n, alphabet int) ([]huffman, error) {
	hs := make([]huffman, n)
	for i := range hs {
		var err error
		if hs[i], err = r.prefixCode(alphabet); err != nil {
			return nil, err
		}
		if r.spent() {
			return nil, errData
		}
	}
	return hs, nil
}

var insertBase = [24]int{0, 1, 2, 3, 4, 5, 6, 8, 10, 14, 18, 26, 34, 50, 66, 98, 130, 194, 322, 578, 1090, 2114, 6210, 22594}
var insertExtra = [24]uint{0, 0, 0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 7, 8, 9, 10, 12, 14, 24}
var copyBase = [24]int{2, 3, 4, 5, 6, 7, 8, 9, 10, 12, 14, 18, 22, 30, 38, 54, 70, 102, 134, 198, 326, 582, 1094, 2118}
var copyExtra = [24]uint{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 7, 8, 9, 10, 24}

// Where the insert and copy codes of each group of 64 begin.
var insertCell = [11]int{0, 0, 0, 0, 8, 8, 0, 16, 8, 16, 16}
var copyCell = [11]int{0, 8, 0, 8, 0, 8, 16, 0, 16, 8, 16}

var ringIndex = [16]int{0, 1, 2, 3, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 1, 1}
var ringOffset = [16]int{0, 0, 0, 0, -1, 1, -2, 2, -3, 3, -1, 1, -2, 2, -3, 3}

// Decode unpacks b. most is how much it may come to: damaged data could claim anything.
func Decode(b []byte, most int) ([]byte, error) {
	r := &reader{b: b}
	window := uint(16)
	if r.bits(1) == 1 {
		if n := r.bits(3); n != 0 {
			window = 17 + uint(n)
		} else if n := r.bits(3); n == 1 {
			return nil, errData
		} else if n != 0 {
			window = 8 + uint(n)
		} else {
			window = 17
		}
	}
	reach := 1<<window - 16
	var out []byte
	ring := [4]int{4, 11, 15, 16} // the last distances, newest first
	for {
		last := r.bits(1) == 1
		if last && r.bits(1) == 1 {
			break
		}
		nibbles := r.bits(2) + 4
		if nibbles == 7 { // nothing for us
			if last || r.bits(1) != 0 {
				return nil, errData
			}
			n := 0
			if k := uint(r.bits(2)); k > 0 {
				n = r.bits(8*k) + 1
			}
			if _, err := r.raw(nil, n); err != nil {
				return nil, err
			}
			continue
		}
		size := r.bits(uint(4*nibbles)) + 1
		if len(out)+size > most {
			return nil, errors.New("brotli: more than expected")
		}
		if !last && r.bits(1) == 1 {
			var err error
			if out, err = r.raw(out, size); err != nil {
				return nil, err
			}
			continue
		}
		var err error
		if out, err = r.block(out, len(out)+size, reach, &ring); err != nil {
			return nil, err
		}
		if last {
			break
		}
	}
	if r.spent() {
		return nil, errData
	}
	return out, nil
}

// raw takes n whole bytes as they are.
func (r *reader) raw(out []byte, n int) ([]byte, error) {
	if r.bits(r.n&7) != 0 {
		return nil, errData
	}
	at := r.pos - int(r.n-min(r.n, r.over))/8
	if r.spent() || n > len(r.b)-at {
		return nil, errData
	}
	if out != nil || n > 0 {
		out = append(out, r.b[at:at+n]...)
	}
	r.pos, r.acc, r.n, r.over = at+n, 0, 0, 0
	return out, nil
}

func (r *reader) block(out []byte, end, reach int, ring *[4]int) ([]byte, error) {
	var kinds [3]blocks // literals, commands, distances
	var err error
	for i := range kinds {
		if kinds[i], err = r.readBlocks(); err != nil {
			return nil, err
		}
	}
	lit, cmd, dst := &kinds[0], &kinds[1], &kinds[2]
	postfix := uint(r.bits(2))
	direct := r.bits(4) << postfix
	modes := make([]uint8, lit.types)
	for i := range modes {
		modes[i] = uint8(r.bits(2))
	}
	litMap, litTrees, err := r.contextMap(64 * lit.types)
	if err != nil {
		return nil, err
	}
	dstMap, dstTrees, err := r.contextMap(4 * dst.types)
	if err != nil {
		return nil, err
	}
	litCodes, err := r.codes(litTrees, 256)
	if err != nil {
		return nil, err
	}
	cmdCodes, err := r.codes(cmd.types, 704)
	if err != nil {
		return nil, err
	}
	dstCodes, err := r.codes(dstTrees, 16+direct+48<<postfix)
	if err != nil {
		return nil, err
	}
	for len(out) < end {
		if r.spent() {
			return nil, errData
		}
		if cmd.left == 0 {
			if err := r.nextBlock(cmd); err != nil {
				return nil, err
			}
		}
		cmd.left--
		c := r.symbol(cmdCodes[cmd.now])
		sameDistance := c < 128
		ins := insertCell[c>>6] + c>>3&7
		cpy := copyCell[c>>6] + c&7
		insert := insertBase[ins] + r.bits(insertExtra[ins])
		length := copyBase[cpy] + r.bits(copyExtra[cpy])
		if insert > end-len(out) {
			return nil, errData
		}
		for range insert {
			if lit.left == 0 {
				if err := r.nextBlock(lit); err != nil {
					return nil, err
				}
			}
			lit.left--
			var p1, p2 byte
			if n := len(out); n > 1 {
				p1, p2 = out[n-1], out[n-2]
			} else if n == 1 {
				p1 = out[0]
			}
			tree := litMap[64*lit.now+int(context(modes[lit.now], p1, p2))]
			out = append(out, byte(r.symbol(litCodes[tree])))
		}
		if len(out) >= end {
			break
		}
		code := 0
		if !sameDistance {
			if dst.left == 0 {
				if err := r.nextBlock(dst); err != nil {
					return nil, err
				}
			}
			dst.left--
			code = r.symbol(dstCodes[dstMap[4*dst.now+min(length-2, 3)]])
		}
		var dist int
		switch {
		case code < 16:
			dist = ring[ringIndex[code]] + ringOffset[code]
			if dist <= 0 {
				return nil, errData
			}
		case code < 16+direct:
			dist = code - 15
		default:
			c := code - direct - 16
			n := 1 + uint(c)>>(postfix+1)
			hi := c >> postfix
			off := (2+hi&1)<<n - 4
			dist = (off+r.bits(n))<<postfix + c&(1<<postfix-1) + direct + 1
		}
		far := min(len(out), reach)
		if dist > far { // a word from the dictionary
			word, err := dictionaryWord(dist-far-1, length)
			if err != nil {
				return nil, err
			}
			if len(word) > end-len(out) {
				return nil, errData
			}
			out = append(out, word...)
			continue
		}
		if code != 0 {
			ring[3], ring[2], ring[1], ring[0] = ring[2], ring[1], ring[0], dist
		}
		if length > end-len(out) {
			return nil, errData
		}
		if at := len(out) - dist; dist >= length {
			out = append(out, out[at:at+length]...)
		} else {
			for i := range length {
				out = append(out, out[at+i])
			}
		}
	}
	return out, nil
}
