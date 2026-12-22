// Package qr draws a short text, such as a link, as a QR code, so that a phone
// can be pointed at it.
package qr

import (
	"errors"
	"fmt"
	"strings"
)

// ErrLong is for texts of more than 106 bytes.
var ErrLong = errors.New("qr: the text is too long")

// Versions 1 to 5 at the lowest correction level, which are a single block.
var data, correction = [...]int{19, 34, 55, 80, 108}, [...]int{7, 10, 15, 20, 26}

// Encode returns the squares of the code, by row; true is dark.
func Encode(text string) ([][]bool, error) {
	v := 0
	for v < len(data) && len(text)+2 > data[v] {
		v++
	}
	if v == len(data) {
		return nil, ErrLong
	}
	// Four bits say "bytes", eight how many, then the text and four zeros.
	words := make([]byte, 0, data[v])
	carry := byte(4)
	for _, b := range append([]byte{byte(len(text))}, text...) {
		words = append(words, carry<<4|b>>4)
		carry = b & 15
	}
	words = append(words, carry<<4)
	for pad := byte(0xEC); len(words) < data[v]; pad ^= 0xEC ^ 0x11 {
		words = append(words, pad)
	}
	words = append(words, remainder(words, correction[v])...)

	size := 21 + 4*v
	dark, fixed := grid(size), grid(size)
	set := func(x, y int, on bool) { dark[y][x], fixed[y][x] = on, true }
	for i := range size {
		set(6, i, i%2 == 0)
		set(i, 6, i%2 == 0)
	}
	for _, c := range [][2]int{{3, 3}, {size - 4, 3}, {3, size - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				if x, y := c[0]+dx, c[1]+dy; x >= 0 && y >= 0 && x < size && y < size {
					d := max(dx, -dx, dy, -dy)
					set(x, y, d != 2 && d != 4)
				}
			}
		}
	}
	if v > 0 {
		for dy := -2; dy <= 2; dy++ {
			for dx := -2; dx <= 2; dx++ {
				set(size-7+dx, size-7+dy, max(dx, -dx, dy, -dy) != 1)
			}
		}
	}
	// The lowest correction level with mask 0, as the standard spells it.
	const format = 0b111011111000100
	for i := range 15 {
		on := format>>i&1 == 1
		switch {
		case i < 6:
			set(8, i, on)
		case i < 8:
			set(8, i+1, on)
		case i == 8:
			set(7, 8, on)
		default:
			set(14-i, 8, on)
		}
		if i < 8 {
			set(size-1-i, 8, on)
		} else {
			set(8, size-15+i, on)
		}
	}
	set(8, size-8, true)

	bit := 0
	for right := size - 1; right > 0; right -= 2 {
		if right == 6 {
			right--
		}
		up := (right+1)&2 == 0
		for i := range size {
			y := i
			if up {
				y = size - 1 - i
			}
			for _, x := range []int{right, right - 1} {
				if fixed[y][x] {
					continue
				}
				on := bit < 8*len(words) && words[bit/8]>>(7-bit%8)&1 == 1
				dark[y][x] = on != ((x+y)%2 == 0)
				bit++
			}
		}
	}
	return dark, nil
}

// SVG is the code as a picture with the white border scanners need.
func SVG(text string) (string, error) {
	squares, err := Encode(text)
	if err != nil {
		return "", err
	}
	var path strings.Builder
	for y, row := range squares {
		for x, on := range row {
			if on {
				fmt.Fprintf(&path, "M%d %dh1v1h-1z", x+4, y+4)
			}
		}
	}
	n := len(squares) + 8
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %[1]d" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h%[1]dv%[1]dH0z"/><path d="%s"/></svg>`, n, path.String()), nil
}

func grid(n int) [][]bool {
	g := make([][]bool, n)
	for i := range g {
		g[i] = make([]bool, n)
	}
	return g
}

// remainder is the Reed-Solomon correction of words.
func remainder(words []byte, n int) []byte {
	gen := make([]byte, n)
	gen[n-1] = 1
	root := byte(1)
	for range n {
		for i := range gen {
			gen[i] = times(gen[i], root)
			if i+1 < n {
				gen[i] ^= gen[i+1]
			}
		}
		root = times(root, 2)
	}
	out := make([]byte, n)
	for _, w := range words {
		f := w ^ out[0]
		copy(out, out[1:])
		out[n-1] = 0
		for i, g := range gen {
			out[i] ^= times(g, f)
		}
	}
	return out
}

// times multiplies in the field of 256 elements QR codes use.
func times(a, b byte) byte {
	var out byte
	for ; b > 0; b >>= 1 {
		if b&1 == 1 {
			out ^= a
		}
		carry := a>>7 == 1
		a <<= 1
		if carry {
			a ^= 0x1D
		}
	}
	return out
}
