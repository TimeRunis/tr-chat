package core

import (
	"slices"
	"strconv"
	"testing"
)

func TestTrimPage(t *testing.T) {
	for _, tt := range []struct {
		rows   []int
		limit  int64
		want   []int
		cursor string
	}{
		{nil, 2, []int{}, ""},
		{[]int{4}, 0, []int{}, ""},
		{[]int{4, 3}, 2, []int{4, 3}, ""},
		{[]int{4, 3, 2}, 2, []int{4, 3}, "3"},
		{[]int{2, 3, 4}, 1, []int{2}, "2"},
	} {
		page := TrimPage(tt.rows, tt.limit, strconv.Itoa)
		if page.Items == nil || !slices.Equal(page.Items, tt.want) || page.More != (tt.cursor != "") ||
			(page.Next != nil) != page.More || page.More && *page.Next != tt.cursor {
			t.Fatalf("TrimPage(%v, %d) = %+v", tt.rows, tt.limit, page)
		}
	}
}
