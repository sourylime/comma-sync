package brotli

// How many words of each length the dictionary has, as a power of two, and where they begin.
var wordBits = [25]uint{0, 0, 0, 0, 10, 10, 11, 11, 10, 10, 10, 10, 10, 9, 9, 8, 7, 7, 8, 7, 7, 6, 6, 5, 5}
var wordStart = func() (at [26]int) {
	for l := 4; l < 25; l++ {
		at[l+1] = at[l] + l<<wordBits[l]
	}
	return at
}()

type change int

const (
	same change = iota
	upperFirst
	upperAll
	cutFirst                // plus how many: 1 to 9
	cutLast  = 9 + cutFirst // likewise
)

type transform struct {
	before string
	do     change
	after  string
}

// dictionaryWord is the word a distance beyond the window stands for (section 8).
func dictionaryWord(n, length int) ([]byte, error) {
	if length < 4 || length > 24 {
		return nil, errData
	}
	b := wordBits[length]
	i, t := n&(1<<b-1), n>>b
	if t >= len(transforms) {
		return nil, errData
	}
	at := wordStart[length] + i*length
	tr := transforms[t]
	out := make([]byte, 0, 40)
	out = append(out, tr.before...)
	word := dictionary[at : at+length]
	switch {
	case tr.do > cutLast:
		word = word[:max(0, length-int(tr.do-cutLast))]
	case tr.do > cutFirst:
		word = word[min(length, int(tr.do-cutFirst)):]
	}
	from := len(out)
	out = append(out, word...)
	switch tr.do {
	case upperFirst:
		upper(out[from:])
	case upperAll:
		for w := out[from:]; len(w) > 0; {
			w = w[upper(w):]
		}
	}
	return append(out, tr.after...), nil
}

// upper changes the first letter, as the format wants it, and says how many bytes that was.
func upper(w []byte) int {
	switch {
	case len(w) == 0:
		return 0
	case w[0] < 0xc0:
		if w[0] >= 'a' && w[0] <= 'z' {
			w[0] ^= 32
		}
		return 1
	case w[0] < 0xe0:
		if len(w) > 1 {
			w[1] ^= 32
		}
		return min(2, len(w))
	}
	if len(w) > 2 {
		w[2] ^= 5
	}
	return min(3, len(w))
}

var transforms = []transform{
	{"", same, ""},
	{"", same, " "},
	{" ", same, " "},
	{"", cutFirst + 1, ""},
	{"", upperFirst, " "},
	{"", same, " the "},
	{" ", same, ""},
	{"s ", same, " "},
	{"", same, " of "},
	{"", upperFirst, ""},
	{"", same, " and "},
	{"", cutFirst + 2, ""},
	{"", cutLast + 1, ""},
	{", ", same, " "},
	{"", same, ", "},
	{" ", upperFirst, " "},
	{"", same, " in "},
	{"", same, " to "},
	{"e ", same, " "},
	{"", same, "\""},
	{"", same, "."},
	{"", same, "\">"},
	{"", same, "\n"},
	{"", cutLast + 3, ""},
	{"", same, "]"},
	{"", same, " for "},
	{"", cutFirst + 3, ""},
	{"", cutLast + 2, ""},
	{"", same, " a "},
	{"", same, " that "},
	{" ", upperFirst, ""},
	{"", same, ". "},
	{".", same, ""},
	{" ", same, ", "},
	{"", cutFirst + 4, ""},
	{"", same, " with "},
	{"", same, "'"},
	{"", same, " from "},
	{"", same, " by "},
	{"", cutFirst + 5, ""},
	{"", cutFirst + 6, ""},
	{" the ", same, ""},
	{"", cutLast + 4, ""},
	{"", same, ". The "},
	{"", upperAll, ""},
	{"", same, " on "},
	{"", same, " as "},
	{"", same, " is "},
	{"", cutLast + 7, ""},
	{"", cutLast + 1, "ing "},
	{"", same, "\n\t"},
	{"", same, ":"},
	{" ", same, ". "},
	{"", same, "ed "},
	{"", cutFirst + 9, ""},
	{"", cutFirst + 7, ""},
	{"", cutLast + 6, ""},
	{"", same, "("},
	{"", upperFirst, ", "},
	{"", cutLast + 8, ""},
	{"", same, " at "},
	{"", same, "ly "},
	{" the ", same, " of "},
	{"", cutLast + 5, ""},
	{"", cutLast + 9, ""},
	{" ", upperFirst, ", "},
	{"", upperFirst, "\""},
	{".", same, "("},
	{"", upperAll, " "},
	{"", upperFirst, "\">"},
	{"", same, "=\""},
	{" ", same, "."},
	{".com/", same, ""},
	{" the ", same, " of the "},
	{"", upperFirst, "'"},
	{"", same, ". This "},
	{"", same, ","},
	{".", same, " "},
	{"", upperFirst, "("},
	{"", upperFirst, "."},
	{"", same, " not "},
	{" ", same, "=\""},
	{"", same, "er "},
	{" ", upperAll, " "},
	{"", same, "al "},
	{" ", upperAll, ""},
	{"", same, "='"},
	{"", upperAll, "\""},
	{"", upperFirst, ". "},
	{" ", same, "("},
	{"", same, "ful "},
	{" ", upperFirst, ". "},
	{"", same, "ive "},
	{"", same, "less "},
	{"", upperAll, "'"},
	{"", same, "est "},
	{" ", upperFirst, "."},
	{"", upperAll, "\">"},
	{" ", same, "='"},
	{"", upperFirst, ","},
	{"", same, "ize "},
	{"", upperAll, "."},
	{"\xc2\xa0", same, ""},
	{" ", same, ","},
	{"", upperFirst, "=\""},
	{"", upperAll, "=\""},
	{"", same, "ous "},
	{"", upperAll, ", "},
	{"", upperFirst, "='"},
	{" ", upperFirst, ","},
	{" ", upperAll, "=\""},
	{" ", upperAll, ", "},
	{"", upperAll, ","},
	{"", upperAll, "("},
	{"", upperAll, ". "},
	{" ", upperAll, "."},
	{"", upperAll, "='"},
	{" ", upperAll, ". "},
	{" ", upperFirst, "=\""},
	{" ", upperAll, "='"},
	{" ", upperFirst, "='"},
}
