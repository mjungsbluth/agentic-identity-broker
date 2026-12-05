package toolpattern

import (
	"strings"
	"testing"
)

func TestEscapeLiteral(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty"},
		{name: "plain", input: "create_pull_request", want: "create_pull_request"},
		{name: "star", input: "*", want: `\*`},
		{name: "backslash", input: `\`, want: `\\`},
		{name: "mixed", input: `a*b\\c`, want: `a\*b\\\\c`},
		{name: "escaped star", input: `\*`, want: `\\\*`},
		{name: "unicode", input: `é*東京\`, want: `é\*東京\\`},
		{name: "binary", input: "\x00\xff*\\", want: "\x00\xff\\*\\\\"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			for range 100 {
				got := EscapeLiteral(test.input)
				if got != test.want {
					t.Fatalf("EscapeLiteral(%q) = %q, want %q", test.input, got, test.want)
				}
				if !match(got, test.input) || match(got, test.input+"x") {
					t.Fatalf("escaped literal %q must match only %q", got, test.input)
				}
			}
		})
	}
}

func TestEscapeLiteralPlainAllocations(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		if got := EscapeLiteral("create_pull_request"); got != "create_pull_request" {
			t.Fatalf("EscapeLiteral() = %q", got)
		}
	})
	if allocs != 0 {
		t.Fatalf("escaping a plain literal allocated %v times, want 0", allocs)
	}
}

func BenchmarkEscapeLiteral(b *testing.B) {
	for _, test := range []struct {
		name  string
		input string
	}{
		{name: "plain", input: "create_pull_request"},
		{name: "escaped", input: `a*b\\c`},
		{name: "long_plain", input: strings.Repeat("x", 1024)},
	} {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				EscapeLiteral(test.input)
			}
		})
	}
}
