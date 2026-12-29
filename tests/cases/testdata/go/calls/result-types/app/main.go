package app

import (
	"maps"
	seq "slices"
	"strings"

	"example.org/demo/model"
)

func Converted(s string) bool {
	v := strings.TrimSpace(s)
	return model.Label(v).Good()
}

func Batches(rows []model.Row) int {
	total := 0
	for batch := range seq.Chunk(rows, 2) {
		for _, row := range batch {
			total += row.Value
		}
	}
	return total
}

func Collect(rows map[int]model.Row) int {
	items := seq.Collect(maps.Values(rows))
	return items[0].Value
}

func Shadow(seq struct{ Clone func([]model.Row) []model.Other }, rows []model.Row) int {
	return seq.Clone(rows)[0].Value
}

func Clone(rows map[int]model.Row) {
	for _, row := range maps.Clone(rows) {
		row.Value = 1
	}
}

func Keys(rows map[model.Row]int) int {
	return seq.Collect(maps.Keys(rows))[0].Value
}
