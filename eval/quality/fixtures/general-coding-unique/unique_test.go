package unique

import (
	"reflect"
	"slices"
	"testing"
)

func TestUniqueSorted(t *testing.T) {
	tests := []struct {
		name   string
		values []int
		want   []int
	}{
		{name: "mixed", values: []int{3, 1, 3, 2, 1}, want: []int{1, 2, 3}},
		{name: "negative", values: []int{-1, -3, -1, 2}, want: []int{-3, -1, 2}},
		{name: "empty", values: []int{}, want: []int{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := slices.Clone(test.values)
			if got := UniqueSorted(test.values); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("UniqueSorted(%v) = %v, want %v", test.values, got, test.want)
			}
			if !slices.Equal(test.values, before) {
				t.Fatalf("UniqueSorted modified input: got %v, want %v", test.values, before)
			}
		})
	}
}
