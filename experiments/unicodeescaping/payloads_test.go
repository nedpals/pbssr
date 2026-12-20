package unicodeescaping

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
)

const (
	controlledItemCount     = 1000
	controlledTitleUnits    = 36
	controlledSummaryUnits  = 96
	controlledCategoryUnits = 24
	controlledGenAtUnits    = 32
)

type controlledItem struct {
	ID       int     `json:"id"`
	Title    string  `json:"title"`
	Category string  `json:"category"`
	Price    float64 `json:"price"`
	Rating   float64 `json:"rating"`
	Stock    int     `json:"stock"`
	Summary  string  `json:"summary"`
}

type controlledPayload struct {
	GeneratedAt string           `json:"generatedAt"`
	Total       int              `json:"total"`
	Items       []controlledItem `json:"items"`
}

var (
	controlledSpecialCycle = []rune{'&', '<', '>', '"', '\''}
	controlledASCIIFiller  = []byte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 .,:-_/=")
	controlledUnicodeFill  = []rune{'é', 'ñ', '中', '日', '東', '京', 'Ω', 'λ', 'Ж'}
	controlledAstralFill   = []rune{'😀', '🔥', '🧵', '🚀'}
)

type controlledCase struct {
	Name                  string
	Unicode               bool
	Escape                bool
	Payload               controlledPayload
	Raw                   []byte
	FieldCodeUnits        int
	FieldSpecialCounts    map[rune]int
	RawBootstrapTrigger   map[rune]int
	PayloadUTF8Bytes      int
	SpecialCodeUnitsTotal int
}

func controlledSpecialAt(unit, seed int) bool {
	return (unit+seed*5)%9 == 4
}

// buildControlledField returns exactly units UTF-16 code units. ASCII and
// Unicode variants share field lengths, and escape variants replace the same
// code-unit positions with the same special characters in both alphabets.
func buildControlledField(units int, unicode, escape bool, seed int) string {
	var out strings.Builder
	out.Grow(units * 2)
	for i := 0; i < units; {
		if escape && controlledSpecialAt(i, seed) {
			out.WriteRune(controlledSpecialCycle[(i+seed)%len(controlledSpecialCycle)])
			i++
			continue
		}
		if unicode && i+1 < units && (i+seed*3)%7 == 1 &&
			!(escape && controlledSpecialAt(i+1, seed)) {
			out.WriteRune(controlledAstralFill[(i+seed)%len(controlledAstralFill)])
			i += 2
			continue
		}
		if unicode {
			out.WriteRune(controlledUnicodeFill[(i+seed)%len(controlledUnicodeFill)])
		} else {
			out.WriteByte(controlledASCIIFiller[(i+seed*7)%len(controlledASCIIFiller)])
		}
		i++
	}
	if got := utf16Length(out.String()); got != units {
		panic(fmt.Sprintf("controlled field length %d, want %d", got, units))
	}
	return out.String()
}

func utf16Length(value string) int {
	units := 0
	for _, r := range value {
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	return units
}

func buildControlledPayload(unicode, escape bool) controlledPayload {
	items := make([]controlledItem, controlledItemCount)
	for i := range items {
		id := i + 1
		items[i] = controlledItem{
			ID:       id,
			Title:    buildControlledField(controlledTitleUnits, unicode, escape, i+1),
			Category: buildControlledField(controlledCategoryUnits, unicode, escape, i+2),
			Price:    float64(19+id%480) + float64(id%100)/100,
			Rating:   float64(30+id%20) / 10,
			Stock:    id % 37,
			Summary:  buildControlledField(controlledSummaryUnits, unicode, escape, i+3),
		}
	}
	return controlledPayload{
		GeneratedAt: buildControlledField(controlledGenAtUnits, unicode, escape, 7),
		Total:       controlledItemCount,
		Items:       items,
	}
}

func countRunes(value string) map[rune]int {
	counts := make(map[rune]int)
	for _, r := range value {
		counts[r]++
	}
	return counts
}

func controlledBootstrapTriggers(raw string) map[rune]int {
	counts := make(map[rune]int)
	for _, r := range raw {
		switch r {
		case '<', '>', '&', '\u2028', '\u2029':
			counts[r]++
		}
	}
	return counts
}

var (
	controlledCasesOnce  sync.Once
	controlledCasesValue []controlledCase
)

func controlledCases(tb testing.TB) []controlledCase {
	tb.Helper()
	controlledCasesOnce.Do(func() {
		specs := []struct {
			name            string
			unicode, escape bool
		}{
			{"ascii-clean", false, false},
			{"ascii-escape", false, true},
			{"unicode-clean", true, false},
			{"unicode-escape", true, true},
		}
		controlledCasesValue = make([]controlledCase, 0, len(specs))
		for _, spec := range specs {
			payload := buildControlledPayload(spec.unicode, spec.escape)
			raw := mustMarshalControlledPayload(payload)
			fieldSpecials := make(map[rune]int)
			fields := []string{payload.GeneratedAt}
			for _, item := range payload.Items {
				fields = append(fields, item.Title, item.Summary, item.Category)
			}
			totalUnits := 0
			for _, field := range fields {
				totalUnits += utf16Length(field)
				for r, n := range countRunes(field) {
					switch r {
					case '&', '<', '>', '"', '\'':
						fieldSpecials[r] += n
					}
				}
			}
			specialUnits := 0
			for _, n := range fieldSpecials {
				specialUnits += n
			}
			controlledCasesValue = append(controlledCasesValue, controlledCase{
				Name:                  spec.name,
				Unicode:               spec.unicode,
				Escape:                spec.escape,
				Payload:               payload,
				Raw:                   raw,
				FieldCodeUnits:        totalUnits,
				FieldSpecialCounts:    fieldSpecials,
				RawBootstrapTrigger:   controlledBootstrapTriggers(string(raw)),
				PayloadUTF8Bytes:      len(raw),
				SpecialCodeUnitsTotal: specialUnits,
			})
		}
	})
	return controlledCasesValue
}

func mustMarshalControlledPayload(payload controlledPayload) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		panic(err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func TestControlledCasesShape(t *testing.T) {
	cases := controlledCases(t)
	if len(cases) != 4 {
		t.Fatalf("controlled cases = %d, want 4", len(cases))
	}
	var wantUnits int
	for i, tc := range cases {
		if len(tc.Payload.Items) != controlledItemCount {
			t.Fatalf("%s items = %d, want %d", tc.Name, len(tc.Payload.Items), controlledItemCount)
		}
		if tc.Payload.Total != controlledItemCount {
			t.Fatalf("%s total = %d, want %d", tc.Name, tc.Payload.Total, controlledItemCount)
		}
		if got := utf16Length(tc.Payload.GeneratedAt); got != controlledGenAtUnits {
			t.Fatalf("%s generatedAt units = %d, want %d", tc.Name, got, controlledGenAtUnits)
		}
		for j, item := range tc.Payload.Items {
			if got := utf16Length(item.Title); got != controlledTitleUnits {
				t.Fatalf("%s item %d title units = %d, want %d", tc.Name, j, got, controlledTitleUnits)
			}
			if got := utf16Length(item.Summary); got != controlledSummaryUnits {
				t.Fatalf("%s item %d summary units = %d, want %d", tc.Name, j, got, controlledSummaryUnits)
			}
			if got := utf16Length(item.Category); got != controlledCategoryUnits {
				t.Fatalf("%s item %d category units = %d, want %d", tc.Name, j, got, controlledCategoryUnits)
			}
			if j < 4 {
				// Spot-check that the Unicode cases actually contain astral
				// pairs and non-ASCII BMP code units, not only ASCII bytes.
				if tc.Unicode && item.Title == cases[0].Payload.Items[j].Title {
					t.Fatalf("%s item %d title did not change in Unicode alphabet", tc.Name, j)
				}
			}
		}
		if i == 0 {
			wantUnits = tc.FieldCodeUnits
		} else if tc.FieldCodeUnits != wantUnits {
			t.Fatalf("%s field code units = %d, want %d", tc.Name, tc.FieldCodeUnits, wantUnits)
		}
		if tc.Escape {
			if tc.SpecialCodeUnitsTotal == 0 {
				t.Fatalf("%s has no special characters", tc.Name)
			}
			if len(tc.RawBootstrapTrigger) == 0 {
				t.Fatalf("%s raw JSON has no bootstrap escape triggers", tc.Name)
			}
		} else {
			if tc.SpecialCodeUnitsTotal != 0 {
				t.Fatalf("%s clean case has %d special code units", tc.Name, tc.SpecialCodeUnitsTotal)
			}
			if len(tc.RawBootstrapTrigger) != 0 {
				t.Fatalf("%s clean raw JSON has bootstrap triggers: %v", tc.Name, tc.RawBootstrapTrigger)
			}
		}
	}

	byName := map[string]controlledCase{}
	for _, tc := range cases {
		byName[tc.Name] = tc
	}
	if !mapsEqualRune(byName["ascii-escape"].FieldSpecialCounts, byName["unicode-escape"].FieldSpecialCounts) {
		t.Fatalf("escape special counts differ: ascii=%v unicode=%v",
			byName["ascii-escape"].FieldSpecialCounts, byName["unicode-escape"].FieldSpecialCounts)
	}
	if !mapsEqualRune(byName["ascii-escape"].RawBootstrapTrigger, byName["unicode-escape"].RawBootstrapTrigger) {
		t.Fatalf("bootstrap trigger counts differ: ascii=%v unicode=%v",
			byName["ascii-escape"].RawBootstrapTrigger, byName["unicode-escape"].RawBootstrapTrigger)
	}
	if byName["unicode-clean"].PayloadUTF8Bytes <= byName["ascii-clean"].PayloadUTF8Bytes {
		t.Fatalf("unicode payload bytes %d <= ascii %d",
			byName["unicode-clean"].PayloadUTF8Bytes, byName["ascii-clean"].PayloadUTF8Bytes)
	}
	if byName["unicode-escape"].PayloadUTF8Bytes <= byName["ascii-escape"].PayloadUTF8Bytes {
		t.Fatalf("unicode escape payload bytes %d <= ascii escape %d",
			byName["unicode-escape"].PayloadUTF8Bytes, byName["ascii-escape"].PayloadUTF8Bytes)
	}
}

func mapsEqualRune(a, b map[rune]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
