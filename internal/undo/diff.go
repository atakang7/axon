package undo

import (
	"bytes"
	"fmt"
	"io/fs"
	"strings"
)

// maxShown is the size up to which a file's changes are worked out line by
// line, and maxCells how much work that may be. Past it, all of it changed.
const (
	maxShown = 1 << 20
	maxCells = 4 << 20
	around   = 3 // lines of context
)

// plainDiff says what changed between two copies the way git does.
func (r *repo) plainDiff(from, to string, files []string) (stat, patch string, err error) {
	a, err := r.tree(from)
	if err != nil {
		return "", "", err
	}
	b, err := r.tree(to)
	if err != nil {
		return "", "", err
	}
	var st, pa strings.Builder
	plus, minus := 0, 0
	for _, f := range files {
		was, had := a[f]
		is, has := b[f]
		fmt.Fprintf(&pa, "diff --git a/%s b/%s\n", f, f)
		left, right := "a/"+f, "b/"+f
		switch {
		case !had:
			fmt.Fprintf(&pa, "new file mode %s\n", gitMode(is.Mode))
			left = "/dev/null"
		case !has:
			fmt.Fprintf(&pa, "deleted file mode %s\n", gitMode(was.Mode))
			right = "/dev/null"
		case gitMode(was.Mode) != gitMode(is.Mode):
			fmt.Fprintf(&pa, "old mode %s\nnew mode %s\n", gitMode(was.Mode), gitMode(is.Mode))
		}
		if was.Hash == is.Hash {
			fmt.Fprintf(&st, " %s | 0\n", f)
			continue
		}
		if was.Size > maxShown || is.Size > maxShown {
			fmt.Fprintf(&st, " %s | too large to show\n", f)
			fmt.Fprintf(&pa, "%s and %s differ, too large to show\n", left, right)
			continue
		}
		var old, now bytes.Buffer
		if had {
			if err := r.content(was, &old); err != nil {
				return "", "", err
			}
		}
		if has {
			if err := r.content(is, &now); err != nil {
				return "", "", err
			}
		}
		if bytes.IndexByte(old.Bytes(), 0) >= 0 || bytes.IndexByte(now.Bytes(), 0) >= 0 {
			fmt.Fprintf(&st, " %s | Bin %d -> %d bytes\n", f, old.Len(), now.Len())
			fmt.Fprintf(&pa, "Binary files %s and %s differ\n", left, right)
			continue
		}
		hunks, more, less := unified(lines(old.String()), lines(now.String()))
		plus, minus = plus+more, minus+less
		fmt.Fprintf(&st, " %s | %d %s\n", f, more+less, strings.Repeat("+", min(more, 30))+strings.Repeat("-", min(less, 30)))
		if hunks != "" { // else an empty file came or went
			fmt.Fprintf(&pa, "--- %s\n+++ %s\n%s", left, right, hunks)
		}
	}
	fmt.Fprintf(&st, " %d files changed, %d insertions(+), %d deletions(-)", len(files), plus, minus)
	return st.String(), pa.String(), nil
}

func gitMode(m fs.FileMode) string {
	switch {
	case m&fs.ModeSymlink != 0:
		return "120000"
	case m&0o100 != 0:
		return "100755"
	}
	return "100644"
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	all := strings.SplitAfter(s, "\n")
	if all[len(all)-1] == "" {
		all = all[:len(all)-1]
	}
	return all
}

type step struct {
	how  byte // ' ', '-' or '+'
	line string
}

// steps turns a into b: line by line what stays, goes and comes.
func steps(a, b []string) []step {
	var head, tail []step
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		head = append(head, step{' ', a[0]})
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		tail = append(tail, step{' ', a[len(a)-1]})
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	i, j := 0, 0
	if w := len(b) + 1; (len(a)+1)*w <= maxCells {
		same := make([]int32, (len(a)+1)*w) // the longest that stays, from i and j on
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i] == b[j] {
					same[i*w+j] = same[(i+1)*w+j+1] + 1
				} else {
					same[i*w+j] = max(same[(i+1)*w+j], same[i*w+j+1])
				}
			}
		}
		for i < len(a) && j < len(b) {
			switch {
			case a[i] == b[j]:
				head = append(head, step{' ', a[i]})
				i, j = i+1, j+1
			case same[(i+1)*w+j] >= same[i*w+j+1]:
				head = append(head, step{'-', a[i]})
				i++
			default:
				head = append(head, step{'+', b[j]})
				j++
			}
		}
	}
	for ; i < len(a); i++ {
		head = append(head, step{'-', a[i]})
	}
	for ; j < len(b); j++ {
		head = append(head, step{'+', b[j]})
	}
	for k := len(tail) - 1; k >= 0; k-- {
		head = append(head, tail[k])
	}
	return head
}

func unified(a, b []string) (hunks string, more, less int) {
	all := steps(a, b)
	near := make([]bool, len(all)) // shown: changed, or close to it
	for i, s := range all {
		if s.how != ' ' {
			for k := max(0, i-around); k <= min(len(all)-1, i+around); k++ {
				near[k] = true
			}
		}
	}
	var out strings.Builder
	at, to := 1, 1 // the line each side is on
	for i := 0; i < len(all); {
		if !near[i] {
			i, at, to = i+1, at+1, to+1
			continue
		}
		var body strings.Builder
		n, m := 0, 0
		for ; i < len(all) && near[i]; i++ {
			s := all[i]
			if s.how != '+' {
				n++
			}
			if s.how != '-' {
				m++
			}
			switch s.how {
			case '+':
				more++
			case '-':
				less++
			}
			body.WriteByte(s.how)
			body.WriteString(s.line)
			if !strings.HasSuffix(s.line, "\n") {
				body.WriteString("\n\\ No newline at end of file\n")
			}
		}
		start := func(line, count int) int {
			if count == 0 {
				return line - 1
			}
			return line
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n%s", start(at, n), n, start(to, m), m, body.String())
		at, to = at+n, to+m
	}
	return out.String(), more, less
}
