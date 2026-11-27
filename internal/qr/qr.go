// Package qr makes QR codes (byte mode, error correction level M, versions
// 1–10, up to 213 bytes) for the labels stuck on drives. Standard library
// only; follows ISO/IEC 18004.
package qr

import (
	"errors"
	"fmt"
	"strings"
)

// Code is a QR code: Size×Size modules, true = dark.
type Code struct {
	Size    int
	Version int
	Modules [][]bool
}

type blocks struct {
	ec     int   // error correction codewords per block
	groups []int // data codewords per block
}

// Level M block structure for versions 1–10.
var table = map[int]blocks{
	1: {10, []int{16}}, 2: {16, []int{28}}, 3: {26, []int{44}}, 4: {18, []int{32, 32}},
	5: {24, []int{43, 43}}, 6: {16, []int{27, 27, 27, 27}}, 7: {18, []int{31, 31, 31, 31}},
	8: {22, []int{38, 38, 39, 39}}, 9: {22, []int{36, 36, 36, 37, 37}}, 10: {26, []int{43, 43, 43, 43, 44}},
}

var alignment = map[int][]int{
	2: {6, 18}, 3: {6, 22}, 4: {6, 26}, 5: {6, 30}, 6: {6, 34},
	7: {6, 22, 38}, 8: {6, 24, 42}, 9: {6, 26, 46}, 10: {6, 28, 50},
}

func dataCap(v int) int {
	n := 0
	for _, g := range table[v].groups {
		n += g
	}
	return n
}

// Encode makes a QR code for text, choosing the smallest version that fits.
func Encode(text string) (*Code, error) {
	data := []byte(text)
	for v := 1; v <= 10; v++ {
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if 4+countBits+8*len(data) <= 8*dataCap(v) {
			return build(v, data, countBits), nil
		}
	}
	return nil, errors.New("text too long for a label QR code (at most about 210 characters)")
}

type bitBuf struct{ bits []bool }

func (b *bitBuf) add(v uint, n int) {
	for i := n - 1; i >= 0; i-- {
		b.bits = append(b.bits, v>>uint(i)&1 == 1)
	}
}

func build(v int, data []byte, countBits int) *Code {
	capBits := 8 * dataCap(v)
	var bb bitBuf
	bb.add(0b0100, 4)
	bb.add(uint(len(data)), countBits)
	for _, c := range data {
		bb.add(uint(c), 8)
	}
	term := capBits - len(bb.bits)
	if term > 4 {
		term = 4
	}
	bb.add(0, term)
	for len(bb.bits)%8 != 0 {
		bb.add(0, 1)
	}
	for pad := uint(0xEC); len(bb.bits) < capBits; pad ^= 0xEC ^ 0x11 {
		bb.add(pad, 8)
	}
	codewords := make([]byte, len(bb.bits)/8)
	for i := range codewords {
		for j := 0; j < 8; j++ {
			if bb.bits[i*8+j] {
				codewords[i] |= 1 << uint(7-j)
			}
		}
	}
	// Split into blocks, add error correction, interleave.
	bl := table[v]
	var dataBlocks, ecBlocks [][]byte
	off := 0
	for _, n := range bl.groups {
		d := codewords[off : off+n]
		off += n
		dataBlocks = append(dataBlocks, d)
		ecBlocks = append(ecBlocks, rsRemainder(d, bl.ec))
	}
	var final []byte
	maxData := bl.groups[len(bl.groups)-1]
	for i := 0; i < maxData; i++ {
		for _, d := range dataBlocks {
			if i < len(d) {
				final = append(final, d[i])
			}
		}
	}
	for i := 0; i < bl.ec; i++ {
		for _, e := range ecBlocks {
			final = append(final, e[i])
		}
	}
	return place(v, final)
}

// ---------- Reed–Solomon over GF(256), polynomial 0x11D ----------

var gfExp, gfLog [512]byte

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

// generator returns the coefficients (highest first, leading 1 omitted) of
// the product of (x - α^i) for i in 0..n-1.
func generator(n int) []byte {
	g := []byte{1}
	for i := 0; i < n; i++ {
		next := make([]byte, len(g)+1)
		for j, c := range g {
			next[j] ^= c
			next[j+1] ^= gfMul(c, gfExp[i])
		}
		g = next
	}
	return g[1:]
}

func rsRemainder(data []byte, n int) []byte {
	g := generator(n)
	rem := make([]byte, n)
	for _, d := range data {
		f := d ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for i := range rem {
			rem[i] ^= gfMul(g[i], f)
		}
	}
	return rem
}

// ---------- module placement ----------

type grid struct {
	n        int
	dark     [][]bool
	reserved [][]bool
}

func newGrid(n int) *grid {
	g := &grid{n: n, dark: make([][]bool, n), reserved: make([][]bool, n)}
	for i := range g.dark {
		g.dark[i] = make([]bool, n)
		g.reserved[i] = make([]bool, n)
	}
	return g
}

// set marks the module at column x, row y as a function module.
func (g *grid) set(x, y int, dark bool) {
	if x >= 0 && y >= 0 && x < g.n && y < g.n {
		g.dark[y][x] = dark
		g.reserved[y][x] = true
	}
}

func (g *grid) finder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			d := max(abs(dx), abs(dy))
			g.set(cx+dx, cy+dy, d != 2 && d != 4)
		}
	}
}

func (g *grid) align(cx, cy int) {
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			g.set(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
		}
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func place(v int, cw []byte) *Code {
	n := 17 + 4*v
	g := newGrid(n)
	for i := 0; i < n; i++ { // timing patterns
		g.set(6, i, i%2 == 0)
		g.set(i, 6, i%2 == 0)
	}
	g.finder(3, 3)
	g.finder(n-4, 3)
	g.finder(3, n-4)
	if pos := alignment[v]; pos != nil {
		last := len(pos) - 1
		for i, a := range pos {
			for j, b := range pos {
				if i == 0 && j == 0 || i == 0 && j == last || i == last && j == 0 {
					continue // overlaps a finder pattern
				}
				g.align(a, b)
			}
		}
	}
	g.formatBits(0) // reserve the format areas (values set later)
	if v >= 7 {
		g.versionBits(v)
	}
	// Zig-zag placement of the codewords.
	i := 0
	total := len(cw) * 8
	for right := n - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < n; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				upward := (right+1)&2 == 0
				y := vert
				if upward {
					y = n - 1 - vert
				}
				if !g.reserved[y][x] && i < total {
					g.dark[y][x] = cw[i>>3]>>(7-uint(i&7))&1 == 1
					i++
				}
			}
		}
	}
	// Choose the mask with the lowest penalty.
	best, bestScore := -1, 1<<30
	var bestGrid [][]bool
	for m := 0; m < 8; m++ {
		t := g.clone()
		t.mask(m)
		t.formatBits(m)
		if s := t.penalty(); s < bestScore {
			best, bestScore, bestGrid = m, s, t.dark
		}
	}
	_ = best
	return &Code{Size: n, Version: v, Modules: bestGrid}
}

func (g *grid) clone() *grid {
	c := newGrid(g.n)
	for y := 0; y < g.n; y++ {
		copy(c.dark[y], g.dark[y])
		copy(c.reserved[y], g.reserved[y])
	}
	return c
}

func (g *grid) mask(m int) {
	for y := 0; y < g.n; y++ {
		for x := 0; x < g.n; x++ {
			if g.reserved[y][x] {
				continue
			}
			var inv bool
			switch m {
			case 0:
				inv = (x+y)%2 == 0
			case 1:
				inv = y%2 == 0
			case 2:
				inv = x%3 == 0
			case 3:
				inv = (x+y)%3 == 0
			case 4:
				inv = (x/3+y/2)%2 == 0
			case 5:
				inv = x*y%2+x*y%3 == 0
			case 6:
				inv = (x*y%2+x*y%3)%2 == 0
			case 7:
				inv = ((x+y)%2+x*y%3)%2 == 0
			}
			if inv {
				g.dark[y][x] = !g.dark[y][x]
			}
		}
	}
}

// formatBits writes level M (bits 00) and the mask number.
func (g *grid) formatBits(mask int) {
	data := 0<<3 | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = rem<<1 ^ (rem>>9)*0x537
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return bits>>uint(i)&1 == 1 }
	n := g.n
	for i := 0; i <= 5; i++ {
		g.set(8, i, bit(i))
	}
	g.set(8, 7, bit(6))
	g.set(8, 8, bit(7))
	g.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		g.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		g.set(n-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		g.set(8, n-15+i, bit(i))
	}
	g.set(8, n-8, true) // the dark module
}

func (g *grid) versionBits(v int) {
	rem := v
	for i := 0; i < 12; i++ {
		rem = rem<<1 ^ (rem>>11)*0x1F25
	}
	bits := v<<12 | rem
	for i := 0; i < 18; i++ {
		b := bits>>uint(i)&1 == 1
		a, c := g.n-11+i%3, i/3
		g.set(a, c, b)
		g.set(c, a, b)
	}
}

// penalty scores a masked symbol (rules N1, N2 and N4 of the standard; the
// finder-like pattern rule is left out – every mask is valid, this only
// picks an easy-to-read one).
func (g *grid) penalty() int {
	n, score := g.n, 0
	for y := 0; y < n; y++ {
		run := 1
		for x := 1; x <= n; x++ {
			if x < n && g.dark[y][x] == g.dark[y][x-1] {
				run++
				continue
			}
			if run >= 5 {
				score += run - 2
			}
			run = 1
		}
	}
	for x := 0; x < n; x++ {
		run := 1
		for y := 1; y <= n; y++ {
			if y < n && g.dark[y][x] == g.dark[y-1][x] {
				run++
				continue
			}
			if run >= 5 {
				score += run - 2
			}
			run = 1
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if g.dark[y][x] {
				dark++
			}
			if x < n-1 && y < n-1 {
				c := g.dark[y][x]
				if g.dark[y][x+1] == c && g.dark[y+1][x] == c && g.dark[y+1][x+1] == c {
					score += 3
				}
			}
		}
	}
	pct := dark * 100 / (n * n)
	score += abs(pct-50) / 5 * 10
	return score
}

// SVG draws the code with a quiet zone of 4 modules, size px wide.
func (c *Code) SVG(px int) string {
	q := 4
	total := c.Size + 2*q
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" shape-rendering="crispEdges">`, total, total, px, px)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, total, total)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Modules[y][x] {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+q, y+q)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}
