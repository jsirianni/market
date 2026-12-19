package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var linePattern = regexp.MustCompile(`^(.+\.go):([1-9][0-9]*)\.([1-9][0-9]*),([1-9][0-9]*)\.([1-9][0-9]*) ([0-9]+) ([0-9]+)$`)

type counter struct {
	statements, hits uint64
}

func parseProfile(data []byte, files map[string]bool) (map[string]counter, error) {
	lines := bufio.NewScanner(bytes.NewReader(data))
	if !lines.Scan() || lines.Text() != "mode: atomic" {
		return nil, errors.New("expected mode: atomic")
	}
	result := make(map[string]counter)
	seen := make(map[string]bool)
	for lines.Scan() {
		row := lines.Text()
		fields := linePattern.FindStringSubmatch(row)
		if fields == nil {
			return nil, fmt.Errorf("malformed coverage line %q", row)
		}
		file := fields[1]
		if _, known := files[file]; !known {
			return nil, fmt.Errorf("unexpected coverage file %s", file)
		}
		var values [6]uint64
		for i, s := range fields[2:] {
			value, err := strconv.ParseUint(s, 10, 32)
			if err != nil {
				return nil, err
			}
			values[i] = value
		}
		// Go emits a zero-length, zero-statement counter for an empty switch case.
		if values[0] > values[2] || (values[0] == values[2] &&
			(values[1] > values[3] || values[1] == values[3] && values[4] > 0)) {
			return nil, fmt.Errorf("invalid block coordinates %s", row)
		}
		key := strings.TrimSuffix(row, " "+fields[6]+" "+fields[7])
		if _, exists := result[key]; exists {
			return nil, fmt.Errorf("duplicate block %s", key)
		}
		result[key] = counter{values[4], values[5]}
		if values[4] > 0 {
			seen[file] = true
		}
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	if len(seen) == 0 {
		return nil, errors.New("no statements in profile")
	}
	for file, required := range files {
		if required && !seen[file] {
			return nil, fmt.Errorf("missing statements for %s", file)
		}
	}
	return result, nil
}

func compare(files map[string]bool, baseline, unit []byte) error {
	want, err := parseProfile(baseline, files)
	if err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	got, err := parseProfile(unit, files)
	if err != nil {
		return fmt.Errorf("unit: %w", err)
	}
	if len(got) != len(want) {
		return fmt.Errorf("unit has %d blocks, expected %d", len(got), len(want))
	}
	var uncovered []error
	for key, expected := range want {
		if expected.hits != 0 {
			return fmt.Errorf("baseline executed %s", key)
		}
		actual, exists := got[key]
		if !exists || actual.statements != expected.statements {
			return fmt.Errorf("missing or changed block %s", key)
		}
		if expected.statements > 0 && actual.hits == 0 {
			uncovered = append(uncovered, fmt.Errorf("uncovered %s (%d statements)", key, actual.statements))
		}
	}
	return errors.Join(uncovered...)
}
