package mcf

import (
	"bytes"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var csvNumber = regexp.MustCompile(`^[-+]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][-+]?[0-9]+)?$`)

// readCSV reads the declared columns of a CSV file under the small profile of
// MCF 1.2-rc.1 section 28.5. The problem names the line, or is "".
func readCSV(data []byte, columns []string) (rows [][]float64, problem string) {
	switch {
	case bytes.HasPrefix(data, []byte("\ufeff")):
		return nil, "a byte-order mark is not allowed"
	case !utf8.Valid(data):
		return nil, "the file is not valid UTF-8"
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for len(lines) > 0 && strings.Trim(lines[len(lines)-1], " \t") == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return nil, "the file is empty"
	}
	fields := func(i int) ([]string, string) {
		switch {
		case strings.Contains(lines[i], "\r"):
			return nil, fmt.Sprintf("line %d: a carriage return without a line feed", i+1)
		case strings.Contains(lines[i], `"`):
			return nil, fmt.Sprintf("line %d: quotation marks are not allowed", i+1)
		}
		list := strings.Split(lines[i], ",")
		for j := range list {
			list[j] = strings.Trim(list[j], " \t")
		}
		return list, ""
	}
	header, problem := fields(0)
	if problem != "" {
		return nil, problem
	}
	at := make([]int, len(columns))
	for i, column := range columns {
		at[i] = -1
		for j, name := range header {
			if name != column {
				continue
			}
			if at[i] >= 0 {
				return nil, fmt.Sprintf("the header has the column %q twice", column)
			}
			at[i] = j
		}
		if at[i] < 0 {
			return nil, fmt.Sprintf("the header has no column %q", column)
		}
	}
	for i := 1; i < len(lines); i++ {
		if len(rows) > maxDatasetRows {
			return rows, "" // the caller reports the limit
		}
		list, problem := fields(i)
		if problem != "" {
			return nil, problem
		}
		if len(list) != len(header) {
			return nil, fmt.Sprintf("line %d has %d field(s), the header %d", i+1, len(list), len(header))
		}
		row := make([]float64, len(columns))
		for j := range row {
			text := list[at[j]]
			if text == "" {
				row[j] = math.NaN()
				continue
			}
			value, err := strconv.ParseFloat(text, 64)
			if !csvNumber.MatchString(text) || err != nil {
				return nil, fmt.Sprintf("line %d: %q is not a number", i+1, clip(text))
			}
			row[j] = value
		}
		rows = append(rows, row)
	}
	return rows, ""
}
