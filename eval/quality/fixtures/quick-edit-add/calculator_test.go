package calculator

import "testing"

func TestAdd(t *testing.T) {
	tests := []struct {
		a, b int
		want int
	}{
		{a: 20, b: 22, want: 42},
		{a: -3, b: 2, want: -1},
		{a: 0, b: 0, want: 0},
	}
	for _, test := range tests {
		if got := Add(test.a, test.b); got != test.want {
			t.Fatalf("Add(%d, %d) = %d, want %d", test.a, test.b, got, test.want)
		}
	}
}
