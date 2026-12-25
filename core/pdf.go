package main

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
)

// A one-page PDF, drawn with lines, areas and the fonts every PDF reader has. Just enough
// for the trip maps, so they need nothing the app doesn't come with. Positions are in points
// from the top left.
type pdfPage struct {
	w, h  float64
	b     bytes.Buffer
	links []pdfLink
	halo  uint32 // the edge around names that are written on top of a map
}

type pdfLink struct {
	x, y, w, h float64
	url        string
}

type pdfFont int

const (
	fontPlain pdfFont = iota + 1
	fontBold
	fontItalic
)

func (p *pdfPage) op(format string, a ...any) { fmt.Fprintf(&p.b, format+"\n", a...) }

// num writes a length as shortly as it can: these files are mostly numbers.
func num(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}

func rgb(hex uint32) string {
	return fmt.Sprintf("%.3f %.3f %.3f", float64(hex>>16&255)/255, float64(hex>>8&255)/255, float64(hex&255)/255)
}

func (p *pdfPage) fillColor(hex uint32) { p.op("%s rg", rgb(hex)) }
func (p *pdfPage) lineColor(hex uint32) { p.op("%s RG", rgb(hex)) }

func (p *pdfPage) rect(x, y, w, h float64) {
	p.op("%s %s %s %s re", num(x), num(p.h-y-h), num(w), num(h))
}

// path adds a line of points to the shape being drawn, leaving out steps too small to see.
func (p *pdfPage) path(pts [][2]float64, closed bool) {
	last := [2]float64{}
	n := 0
	for i, q := range pts {
		if n > 0 && i < len(pts)-1 && abs(q[0]-last[0])+abs(q[1]-last[1]) < 0.35 {
			continue
		}
		op := "l"
		if n == 0 {
			op = "m"
		}
		p.op("%s %s %s", num(q[0]), num(p.h-q[1]), op)
		last = q
		n++
	}
	if closed && n > 0 {
		p.op("h")
	}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func (p *pdfPage) dot(x, y, r float64) {
	const k = 0.5523
	y = p.h - y
	p.op("%s %s m", num(x+r), num(y))
	for _, c := range [][6]float64{{1, k, k, 1, 0, 1}, {-k, 1, -1, k, -1, 0}, {-1, -k, -k, -1, 0, -1}, {k, -1, 1, -k, 1, 0}} {
		p.op("%s %s %s %s %s %s c", num(x+c[0]*r), num(y+c[1]*r), num(x+c[2]*r), num(y+c[3]*r), num(x+c[4]*r), num(y+c[5]*r))
	}
}

// text writes s starting at x, y (its baseline), turned by cos and sin. With a halo it gets
// an edge in the page's halo colour, so that it can be read on top of a map.
func (p *pdfPage) text(s string, f pdfFont, size, x, y, cos, sin float64, color uint32, halo float64) {
	draw := func(mode int) {
		p.op("BT /F%d %s Tf %d Tr %.4f %.4f %.4f %.4f %s %s Tm (%s) Tj ET", f, num(size), mode,
			cos, sin, -sin, cos, num(x), num(p.h-y), pdfEscape(pdfText(s)))
	}
	if halo > 0 {
		p.lineColor(p.halo)
		p.op("%s w 1 j", num(halo))
		draw(1)
	}
	p.fillColor(color)
	draw(0)
}

func pdfEscape(b []byte) string {
	return strings.NewReplacer(`\`, `\\`, `(`, `\(`, `)`, `\)`).Replace(string(b))
}

// The PDF fonts know Western European letters; others are written without their accents.
var (
	pdfExtra = map[rune]byte{'€': 0x80, '…': 0x85, 'Š': 0x8a, 'Œ': 0x8c, 'Ž': 0x8e, '‘': 0x91, '’': 0x92,
		'“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97, 'š': 0x9a, 'œ': 0x9c, 'ž': 0x9e, 'Ÿ': 0x9f}
	pdfPlain = func() map[rune]byte {
		m := map[rune]byte{}
		for _, set := range strings.Fields("AĀĂĄ aāăą CĆĈĊČ cćĉċč DĎĐ dďđ EĒĔĖĘĚ eēĕėęě GĜĞĠĢ gĝğġģ HĤĦ hĥħ IĨĪĬĮİ iĩīĭįı JĴ jĵ KĶ kķ LĹĻĽŁ lĺļľł NŃŅŇ nńņňŉ OŌŎŐ oōŏő RŔŖŘ rŕŗř SŚŜŞȘ sśŝşș TŢŤŦȚ tţťŧț UŨŪŬŮŰŲ uũūŭůűų WŴ wŵ YŶ yŷ ZŹŻ zźż") {
			r := []rune(set)
			for _, c := range r[1:] {
				m[c] = byte(r[0])
			}
		}
		return m
	}()
)

// pdfText is s in the fonts' own letters, or nil when it is in a script they don't have.
func pdfText(s string) []byte {
	var out []byte
	for _, r := range s {
		switch {
		case r >= 32 && r < 127, r >= 0xa0 && r <= 0xff:
			out = append(out, byte(r))
		case pdfExtra[r] != 0:
			out = append(out, pdfExtra[r])
		case pdfPlain[r] != 0:
			out = append(out, pdfPlain[r])
		default:
			return nil
		}
	}
	return out
}

// Helvetica's letter widths, from the space to the tilde, in thousandths of the font size.
var helvetica = [95]int{278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584}

func textWidth(s string, f pdfFont, size float64) float64 {
	w := 0
	for _, c := range pdfText(s) {
		switch {
		case c < 127:
			w += helvetica[c-32]
		case c >= 0xc0 && c < 0xe0:
			w += 690
		case c == 0x95 || c == 0xb7:
			w += 300
		default:
			w += 540
		}
	}
	if f == fontBold {
		return float64(w) * size / 1000 * 1.06
	}
	return float64(w) * size / 1000
}

// bytes is the finished file. note goes into a comment near the start, where it is quick to
// find again.
func (p *pdfPage) bytes(title, note string) []byte {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	_, _ = zw.Write(p.b.Bytes())
	_ = zw.Close()

	var annots strings.Builder
	for _, l := range p.links {
		fmt.Fprintf(&annots, "<</Type/Annot/Subtype/Link/Border[0 0 0]/Rect[%s %s %s %s]/A<</S/URI/URI(%s)>>>>",
			num(l.x), num(p.h-l.y-l.h), num(l.x+l.w), num(p.h-l.y), pdfEscape([]byte(l.url)))
	}
	font := func(name string) string {
		return "<</Type/Font/Subtype/Type1/BaseFont/" + name + "/Encoding/WinAnsiEncoding>>"
	}
	objs := []string{
		"<</Type/Catalog/Pages 2 0 R>>",
		"<</Type/Pages/Kids[3 0 R]/Count 1>>",
		fmt.Sprintf("<</Type/Page/Parent 2 0 R/MediaBox[0 0 %s %s]/Contents 4 0 R/Resources<</Font<</F1 5 0 R/F2 6 0 R/F3 7 0 R>>>>/Annots[%s]>>",
			num(p.w), num(p.h), annots.String()),
		fmt.Sprintf("<</Length %d/Filter/FlateDecode>>stream\n%s\nendstream", z.Len(), z.String()),
		font("Helvetica"), font("Helvetica-Bold"), font("Helvetica-Oblique"),
		fmt.Sprintf("<</Title(%s)/Creator(Comma Sync)>>", pdfEscape(pdfText(title))),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3 " + note + "\n")
	at := make([]int, len(objs))
	for i, o := range objs {
		at[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, a := range at {
		fmt.Fprintf(&out, "%010d 00000 n \n", a)
	}
	fmt.Fprintf(&out, "trailer\n<</Size %d/Root 1 0 R/Info %d 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, len(objs), xref)
	return out.Bytes()
}
