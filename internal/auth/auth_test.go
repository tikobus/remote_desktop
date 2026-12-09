package auth

import "testing"

func TestGenerateCode(t *testing.T) {
	for _, digits := range []int{4, 6, 8} {
		code, err := GenerateCode(digits)
		if err != nil {
			t.Fatalf("GenerateCode(%d): %v", digits, err)
		}
		if len(code) != digits {
			t.Fatalf("len = %d, want %d (code=%q)", len(code), digits, code)
		}
		for _, c := range code {
			if c < '0' || c > '9' {
				t.Fatalf("non-digit %q in %q", c, code)
			}
		}
	}
}

func TestGenerateCodeInvalidDigits(t *testing.T) {
	if _, err := GenerateCode(0); err == nil {
		t.Fatal("expected error for 0 digits")
	}
	if _, err := GenerateCode(100); err == nil {
		t.Fatal("expected error for too many digits")
	}
}

func TestEqual(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"123456", "123456", true},
		{"123456", "123457", false},
		{"123456", "12345", false},
		{"", "", true},
	}
	for _, c := range cases {
		if got := Equal(c.a, c.b); got != c.want {
			t.Fatalf("Equal(%q,%q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
